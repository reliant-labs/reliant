// Copyright (c) 2026 Reliant Labs

/**
 * A campaign's Results panel: rows by channel and by item, a withheld count
 * as "<3" (never a number), the caveat, and the empty, not-tagged and
 * analytics-unavailable states.
 */

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { cleanup, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { GtmAdPlatform } from "@/gen/reliant/v1/gtm_ads_pb";
import { GtmAttributionAdSpendSchema, GtmAttributionChannelSchema, GtmAttributionRowSchema, GtmChannelSchema, GtmItemFormat } from "@/gen/reliant/v1/gtm_pb";

import { renderGtm } from "../../shared/__tests__/gtmHarness";
import { formatMinor } from "../../shared/money";
import { conversionText, countText, ResultsPanel, rowLabel } from "../Results";

afterEach(() => cleanup());

const linkedin = create(GtmChannelSchema, { id: "ch-li", key: "linkedin", name: "LinkedIn" });
const caveat = "Visitors who allowed analytics, on links GTM tagged: a floor, not a census.";

function render(response: unknown) {
  return renderGtm(<ResultsPanel campaignId="c-1" name="Launch" channels={[linkedin]} />, { "GtmService.GetCampaignAttribution": response as never });
}

describe("ResultsPanel", () => {
  it("shows results by channel and by item, a withheld count as <3", async () => {
    render({
      response: {
        caveat,
        hiddenGroups: 2,
        rows: [
          create(GtmAttributionRowSchema, { utmCampaign: "launch", utmContent: "it-1", utmSource: "linkedin", itemId: "it-1", itemTitle: "Launch post", itemFormat: GtmItemFormat.SHORT_POST, channelId: "ch-li", visitorDays: 40n, signups: 3n }),
          create(GtmAttributionRowSchema, { utmCampaign: "launch", utmContent: "step-2", utmSource: "email", emailStep: 2, visitorDays: 5n, signupsHidden: true }),
        ],
        channels: [
          create(GtmAttributionChannelSchema, { utmSource: "linkedin", channelId: "ch-li", visitorDays: 40n, signups: 3n }),
          create(GtmAttributionChannelSchema, { utmSource: "email", visitorDays: 5n, partial: true }),
        ],
      },
    });
    const byItem = await screen.findByRole("table", { name: "By item" });
    const post = within(byItem).getByText("Launch post (Short post)").closest("tr")!;
    expect(within(post).getByText("40")).toBeInTheDocument();
    expect(within(post).getByText("7.5%")).toBeInTheDocument();
    const email = within(byItem).getByText("Email, follow-up 1").closest("tr")!;
    expect(within(email).getByText("<3")).toBeInTheDocument();
    const byChannel = screen.getByRole("table", { name: "By channel" });
    expect(within(byChannel).getByText("LinkedIn")).toBeInTheDocument();
    expect(within(byChannel).getByText("5+")).toBeInTheDocument();
    expect(screen.getByTestId("gtm-results-caveat")).toHaveTextContent(`${caveat} 2 small groups are hidden or withheld (fewer than 3).`);
  });

  it("shows the ad spend, the cost per sign-up and each ad's spend", async () => {
    render({
      response: {
        caveat,
        spendMinor: 12_000n,
        spendCurrency: "USD",
        costPerSignupMinor: 4_000n,
        adSpend: [create(GtmAttributionAdSpendSchema, { itemId: "it-ad", itemTitle: "Search ad", platform: GtmAdPlatform.GOOGLE_ADS, spendMinor: 12_000n, currency: "USD", impressions: 900n, clicks: 40n })],
        rows: [create(GtmAttributionRowSchema, { utmCampaign: "launch", utmContent: "it-ad", utmSource: "google", itemId: "it-ad", itemTitle: "Search ad", itemFormat: GtmItemFormat.AD, visitorDays: 30n, signups: 3n, spendMinor: 12_000n, currency: "USD" })],
        channels: [create(GtmAttributionChannelSchema, { utmSource: "google", visitorDays: 30n, signups: 3n, spendMinor: 12_000n })],
      },
    });
    const spend = await screen.findByTestId("gtm-results-ad-spend");
    expect(spend).toHaveTextContent(`Ad spend: ${formatMinor(12_000n, "USD")}`);
    expect(spend).toHaveTextContent(`Cost per sign-up: ${formatMinor(4_000n, "USD")}`);
    const ads = screen.getByRole("table", { name: "Ad spend" });
    expect(within(within(ads).getByText("Search ad").closest("tr")!).getByText(formatMinor(12_000n, "USD"))).toBeInTheDocument();
    const byItem = screen.getByRole("table", { name: "By item" });
    expect(within(byItem).getByRole("columnheader", { name: "Spend" })).toBeInTheDocument();
    expect(screen.getByTestId("gtm-results-caveat")).toHaveTextContent(caveat);
  });

  it("leaves out the cost per sign-up when it is 0", async () => {
    render({ response: { caveat, spendMinor: 500n, spendCurrency: "USD", rows: [], channels: [] } });
    expect(await screen.findByTestId("gtm-results-ad-spend")).not.toHaveTextContent("Cost per sign-up");
  });

  it("says how tagging starts for a campaign never tagged", async () => {
    render({ response: { notTagged: true } });
    expect(await screen.findByTestId("gtm-results-not-tagged")).toHaveTextContent("None of this campaign's links has been tagged yet.");
  });

  it("still shows a campaign's ad spend when none of its links is tagged", async () => {
    render({
      response: {
        notTagged: true,
        spendMinor: 12_000n,
        spendCurrency: "USD",
        adSpend: [create(GtmAttributionAdSpendSchema, { itemId: "it-ad", itemTitle: "Search ad", platform: GtmAdPlatform.GOOGLE_ADS, spendMinor: 12_000n, currency: "USD", impressions: 900n, clicks: 40n })],
      },
    });
    expect(await screen.findByTestId("gtm-results-not-tagged")).toBeInTheDocument();
    expect(screen.getByTestId("gtm-results-ad-spend")).toHaveTextContent("$120.00");
  });

  it("says so when nothing came in", async () => {
    render({ response: { caveat, rows: [], channels: [] } });
    expect(await screen.findByTestId("gtm-results-empty")).toBeInTheDocument();
  });

  it("asks to connect product analytics when it is not configured", async () => {
    render({ error: new ConnectError("product analytics is not configured", Code.Unavailable) });
    expect(await screen.findByTestId("gtm-results-unavailable")).toHaveTextContent("Connect product analytics");
  });
});

describe("result helpers", () => {
  it("never prints a withheld count or a conversion over one", () => {
    expect(countText(2n, true)).toBe("<3");
    expect(countText(1200n, false)).toBe((1200).toLocaleString());
    expect(conversionText(40n, false, 3n, false)).toBe("7.5%");
    expect(conversionText(40n, false, 0n, true)).toBe("");
    expect(conversionText(0n, false, 3n, false)).toBe("");
    expect(rowLabel(create(GtmAttributionRowSchema, { emailStep: 1 }))).toBe("Email, first send");
    expect(rowLabel(create(GtmAttributionRowSchema, { utmContent: "(other)" }))).toBe("Links GTM did not tag");
  });
});
