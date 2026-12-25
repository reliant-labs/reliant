// Copyright (c) 2026 Reliant Labs

/**
 * GTM › In review over GtmService (a mock transport): every page of the items
 * in review, the sends whose outcome is unknown above them, a row opening its
 * item's dialog, and the empty and error states.
 */

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GtmItemFormat, GtmItemSchema, GtmItemStatus, type ListItemsRequest } from "@/gen/reliant/v1/gtm_pb";

import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { ReviewView } from "../ReviewPage";

vi.mock("@/lib/toast-manager", () => ({ toast: { success: vi.fn(), warning: vi.fn(), error: vi.fn() } }));

afterEach(() => cleanup());

const email = (id: string, status: GtmItemStatus, approvalHash = "") =>
  create(GtmItemSchema, { id, orgId: TEST_ORG, title: `Email ${id}`, format: GtmItemFormat.EMAIL, status, approvalHash, emailTo: [`${id}@example.com`], revision: 1 });
const one = email("one", GtmItemStatus.REVIEW);
const two = email("two", GtmItemStatus.REVIEW);
const held = email("held", GtmItemStatus.APPROVED, "hash");

const reads = {
  "GtmService.ListCampaigns": { response: { campaigns: [] } },
  "GtmService.ListChannels": { response: { channels: [] } },
  "GtmService.ListAssets": { response: { assets: [] } },
  "GtmService.CheckClaims": { response: { findings: [] } },
};
const render = (list: (req: ListItemsRequest) => unknown) =>
  renderGtm(<ReviewView />, { ...reads, "GtmService.ListItems": (req: unknown) => list(req as ListItemsRequest), "GtmService.GetItem": () => ({ item: held }) }, { path: "/gtm/review" });

describe("ReviewView", () => {
  it("lists every page of the items in review, and the sends in doubt apart from them", async () => {
    render((r) => {
      if (r.sendInDoubt) return { items: [held] };
      expect(r.status).toBe(GtmItemStatus.REVIEW);
      return r.pageToken === "p2" ? { items: [two] } : { items: [one], nextPageToken: "p2" };
    });
    const list = await screen.findByRole("list", { name: "Posts and emails in review" });
    expect(within(list).getAllByRole("button").map((b) => b.textContent)).toEqual([expect.stringContaining("Email one"), expect.stringContaining("Email two")]);
    const doubt = screen.getByRole("list", { name: "Emails that may not have gone out" });
    expect(within(doubt).getByRole("button")).toHaveTextContent(/Email held.*Send in doubt/);
  });

  it("lists the person's own, and everyone's when asked, in the URL", async () => {
    const { router } = render((r) => ({ items: r.sendInDoubt ? [] : r.forMe ? [one] : [one, two] }));
    await screen.findByRole("button", { name: /Email one/ });
    expect(screen.queryByRole("button", { name: /Email two/ })).toBeNull();
    expect(screen.getByRole("button", { name: "For me" })).toHaveAttribute("aria-pressed", "true");
    fireEvent.click(screen.getByRole("button", { name: "Everyone" }));
    expect(await screen.findByRole("button", { name: /Email two.*No reviewer/ })).toBeInTheDocument();
    expect(router.state.location.search).toEqual({ show: "everyone" });
  });

  it("opens a send in doubt where it is settled", async () => {
    render((r) => ({ items: r.sendInDoubt ? [held] : [] }));
    fireEvent.click(await screen.findByRole("button", { name: /Email held/ }));
    expect(await within(await screen.findByRole("dialog")).findByTestId("gtm-held-send")).toBeInTheDocument();
  });

  it("says nothing is in review only when neither list has anything", async () => {
    render(() => ({ items: [] }));
    expect(await screen.findByTestId("gtm-review-empty")).toHaveTextContent("Nothing for you to review");
  });

  it("says when either list could not be read, with Try again", async () => {
    let fail = true;
    render((r) => {
      if (r.sendInDoubt && fail) throw new ConnectError("boom", Code.Internal);
      return { items: r.sendInDoubt ? [] : [one] };
    });
    expect(await screen.findByText("Couldn't load what's in review")).toBeInTheDocument();
    fail = false;
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(screen.getByRole("button", { name: /Email one/ })).toBeInTheDocument());
  });
});
