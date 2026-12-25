// Copyright (c) 2026 Reliant Labs

/**
 * The ad card: each press shows its calls' exact JSON and sends the hash it
 * showed; a blocked press is disabled with its reason (Pause never is);
 * Activate asks first; a stale card (Aborted) says so; a busy ad has no
 * button. Plus the money helpers the card and the caps form share.
 */

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GtmAdCallSchema, GtmAdPlatform, GtmAdPressKind, GtmAdPressSchema, GtmAdSchema, GtmAdStatus, type GtmAd } from "@/gen/reliant/v1/gtm_ads_pb";

import { AdCard, STALE_AD_MESSAGE } from "../AdCard";
import { currencyExponent, formatMinor, majorToMinor, minorToMajorText } from "../money";
import { renderGtm, TEST_ORG } from "./gtmHarness";

afterEach(() => cleanup());

const createArgs = '{\n  "customer_id": "123",\n  "name": "Weekly Box",\n  "status": "PAUSED"\n}';
const statusArgs = '{\n  "campaign_id": "2100001",\n  "status": "ENABLED"\n}';

function adWith(kind: GtmAdPressKind, status: GtmAdStatus, press: Record<string, unknown> = {}): GtmAd {
  const args = kind === GtmAdPressKind.CREATE_PAUSED ? createArgs : statusArgs;
  return create(GtmAdSchema, {
    id: "ad-1", itemId: "item-ad", campaignId: "c-1", platform: GtmAdPlatform.GOOGLE_ADS, accountId: "123-456-7890", currency: "USD",
    dailyCapMinor: 2000n, lifetimeCapMinor: 30000n, status, revision: 2, finalUrl: "https://example.com/?utm_source=google",
    nextPress: create(GtmAdPressSchema, {
      kind, hash: "h-abc",
      calls: [create(GtmAdCallSchema, { action: "cogny/x@1", tool: kind === GtmAdPressKind.CREATE_PAUSED ? "cogny__google_ads_create_campaign" : "cogny__google_ads_update_campaign_status", argumentsJson: args })],
      ...press,
    }),
  });
}

describe("AdCard", () => {
  it.each([
    [GtmAdPressKind.CREATE_PAUSED, GtmAdStatus.DRAFT, "Create paused", "cogny__google_ads_create_campaign", createArgs],
    [GtmAdPressKind.ACTIVATE, GtmAdStatus.PAUSED, "Activate", "cogny__google_ads_update_campaign_status", statusArgs],
    [GtmAdPressKind.PAUSE, GtmAdStatus.ACTIVE, "Pause", "cogny__google_ads_update_campaign_status", statusArgs],
  ])("shows the %s press with its calls' JSON", (kind, status, title, tool, args) => {
    renderGtm(<AdCard ad={adWith(kind, status)} />, {});
    return screen.findByTestId("gtm-ad-press").then((press) => {
      expect(within(press).getByRole("heading", { name: title })).toBeInTheDocument();
      const call = within(press).getByTestId("gtm-ad-call");
      expect(within(call).getByText(tool)).toBeInTheDocument();
      expect(call.querySelector("pre")?.textContent).toBe(args);
      expect(within(press).getByRole("button", { name: title })).toBeEnabled();
    });
  });

  it("sends the hash it showed on Create paused", async () => {
    const pressed = vi.fn(() => ({ ad: adWith(GtmAdPressKind.ACTIVATE, GtmAdStatus.PAUSED) }));
    renderGtm(<AdCard ad={adWith(GtmAdPressKind.CREATE_PAUSED, GtmAdStatus.DRAFT)} />, { "GtmService.CreateAdPaused": pressed });
    fireEvent.click(await screen.findByRole("button", { name: "Create paused" }));
    await waitFor(() => expect(pressed).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, id: "ad-1", expectedHash: "h-abc" })));
  });

  it("asks before Activate, saying the daily cap, then sends the hash", async () => {
    const pressed = vi.fn(() => ({ ad: adWith(GtmAdPressKind.PAUSE, GtmAdStatus.ACTIVE) }));
    renderGtm(<AdCard ad={adWith(GtmAdPressKind.ACTIVATE, GtmAdStatus.PAUSED, { needsAdmin: true, note: "Also approves one pause at the lifetime cap." })} />, {
      "GtmService.ActivateAd": pressed,
    });
    expect(await screen.findByText("Only an organization owner or admin can activate.")).toBeInTheDocument();
    expect(screen.getByText("Also approves one pause at the lifetime cap.")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Activate" }));
    const confirm = await screen.findByTestId("gtm-ad-activate-confirm");
    expect(confirm).toHaveTextContent(`This starts spending up to ${formatMinor(2000n, "USD")} a day`);
    expect(pressed).not.toHaveBeenCalled();
    const buttons = screen.getAllByRole("button", { name: "Activate" });
    fireEvent.click(buttons[buttons.length - 1]);
    await waitFor(() => expect(pressed).toHaveBeenCalledWith(expect.objectContaining({ id: "ad-1", expectedHash: "h-abc" })));
  });

  it("disables a blocked Create paused or Activate with the reason; never Pause", async () => {
    const reason = "The org's ad caps are not set.";
    for (const [kind, status, title] of [
      [GtmAdPressKind.CREATE_PAUSED, GtmAdStatus.DRAFT, "Create paused"],
      [GtmAdPressKind.ACTIVATE, GtmAdStatus.PAUSED, "Activate"],
    ] as const) {
      renderGtm(<AdCard ad={adWith(kind, status, { blockedReason: reason })} />, {});
      expect(await screen.findByRole("button", { name: title })).toBeDisabled();
      expect(screen.getByTestId("gtm-ad-blocked")).toHaveTextContent(reason);
      cleanup();
    }
    renderGtm(<AdCard ad={adWith(GtmAdPressKind.PAUSE, GtmAdStatus.ACTIVE, { blockedReason: reason })} />, {});
    expect(await screen.findByRole("button", { name: "Pause" })).toBeEnabled();
  });

  it("says a stale card changed and reads the ad again", async () => {
    const reread = vi.fn(() => ({ ads: [] }));
    renderGtm(<AdCard ad={adWith(GtmAdPressKind.PAUSE, GtmAdStatus.ACTIVE)} />, {
      "GtmService.PauseAd": { error: new ConnectError("ad changed", Code.Aborted) },
      "GtmService.ListAds": reread,
    });
    fireEvent.click(await screen.findByRole("button", { name: "Pause" }));
    expect(await screen.findByTestId("gtm-ad-press-message")).toHaveTextContent(STALE_AD_MESSAGE);
  });

  it("shows the server's words for any other refusal", async () => {
    renderGtm(<AdCard ad={adWith(GtmAdPressKind.CREATE_PAUSED, GtmAdStatus.DRAFT)} />, {
      "GtmService.CreateAdPaused": { error: new ConnectError("the start date has passed", Code.FailedPrecondition) },
    });
    fireEvent.click(await screen.findByRole("button", { name: "Create paused" }));
    expect(await screen.findByTestId("gtm-ad-press-message")).toHaveTextContent("the start date has passed");
  });

  it("shows a busy ad without a button, and its last error", async () => {
    renderGtm(<AdCard ad={create(GtmAdSchema, { ...adWith(GtmAdPressKind.PAUSE, GtmAdStatus.UPDATING), lastError: "The platform timed out." })} />, {});
    expect(await screen.findByTestId("gtm-ad-busy")).toBeInTheDocument();
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent("The platform timed out.");
    expect(screen.getByText("Updating")).toBeInTheDocument();
  });
});

describe("money", () => {
  it("uses each currency's own minor unit", () => {
    expect(currencyExponent("USD")).toBe(2);
    expect(currencyExponent("JPY")).toBe(0);
    expect(majorToMinor("12.5", "USD")).toBe(1250n);
    expect(majorToMinor("1,200", "JPY")).toBe(1200n);
    expect(majorToMinor("1.5", "JPY")).toBeNull();
    expect(majorToMinor("abc", "USD")).toBeNull();
    expect(minorToMajorText(1250n, "USD")).toBe("12.50");
    expect(minorToMajorText(5n, "USD")).toBe("0.05");
    expect(minorToMajorText(1200n, "JPY")).toBe("1200");
  });
});
