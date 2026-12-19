// Copyright (c) 2026 Reliant Labs

/**
 * GTM settings › Ad caps: shows the org's caps and sends amounts typed in
 * major units as minor units of the currency (cents for USD, yen for JPY).
 */

import { create } from "@bufbuild/protobuf";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GtmAdCapsSchema } from "@/gen/reliant/v1/gtm_ads_pb";

import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { AdCapsSettings } from "../AdCapsSettings";

afterEach(() => cleanup());

async function fill(currency: string, daily: string, lifetime: string) {
  const saved = vi.fn((req: unknown) => ({ caps: create(GtmAdCapsSchema, { currency: (req as { currency: string }).currency }) }));
  renderGtm(<AdCapsSettings />, { "GtmService.ListAds": { response: { ads: [] } }, "GtmService.SetAdCaps": saved });
  await waitFor(() => expect(screen.getByTestId("gtm-ad-caps-current")).toHaveTextContent("Not set"));
  fireEvent.change(screen.getByLabelText("Currency"), { target: { value: currency } });
  fireEvent.change(screen.getByLabelText("Max per day"), { target: { value: daily } });
  fireEvent.change(screen.getByLabelText("Max per ad in all"), { target: { value: lifetime } });
  fireEvent.click(screen.getByRole("button", { name: "Save caps" }));
  return saved;
}

describe("AdCapsSettings", () => {
  it("shows the caps and who set them", async () => {
    renderGtm(<AdCapsSettings />, {
      "GtmService.ListAds": { response: { ads: [], caps: create(GtmAdCapsSchema, { currency: "USD", maxDailyMinor: 5000n, maxLifetimeMinor: 100000n, updatedBy: "Ana" }) } },
    });
    await waitFor(() => expect(screen.getByTestId("gtm-ad-caps-current")).toHaveTextContent(/Set by Ana/));
    expect((screen.getByLabelText("Max per day") as HTMLInputElement).value).toBe("50.00");
  });

  it("sends USD in cents", async () => {
    const saved = await fill("USD", "25.5", "300");
    await waitFor(() => expect(saved).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, currency: "USD", maxDailyMinor: 2550n, maxLifetimeMinor: 30000n })));
  });

  it("sends JPY in yen", async () => {
    const saved = await fill("JPY", "3000", "50000");
    await waitFor(() => expect(saved).toHaveBeenCalledWith(expect.objectContaining({ currency: "JPY", maxDailyMinor: 3000n, maxLifetimeMinor: 50000n })));
  });
});
