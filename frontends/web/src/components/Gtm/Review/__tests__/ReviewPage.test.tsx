// Copyright (c) 2026 Reliant Labs

/**
 * GTM › In review over GtmService (a mock transport): every page of the items
 * in review, the sends whose outcome is unknown above them, a row opening its
 * item's dialog, the empty and error states, and API servers older than the
 * page.
 */

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GtmItemFormat, GtmItemSchema, GtmItemStatus, type ListItemsRequest } from "@/gen/reliant/v1/gtm_pb";

import type { MockHandlers } from "@/lib/test-utils";

import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { ReviewView } from "../ReviewPage";

vi.mock("@/lib/toast-manager", () => ({ toast: { success: vi.fn(), warning: vi.fn(), error: vi.fn() } }));

afterEach(() => cleanup());

const email = (id: string, status: GtmItemStatus, approvalHash = "") =>
  create(GtmItemSchema, { id, orgId: TEST_ORG, title: `Email ${id}`, format: GtmItemFormat.EMAIL, status, approvalHash, emailTo: [`${id}@example.com`], revision: 1 });
const one = email("one", GtmItemStatus.REVIEW);
const two = email("two", GtmItemStatus.REVIEW);
const held = email("held", GtmItemStatus.APPROVED, "hash");
/** What an API server that ignores send_in_doubt lists for it. */
const everything = [email("draft", GtmItemStatus.DRAFT), email("approved", GtmItemStatus.APPROVED), email("sent", GtmItemStatus.SENT, "hash"), held];

const reads = {
  "GtmService.GetGtmAttention": { response: { inReview: 1, sendsInDoubt: 1 } },
  "GtmService.ListCampaigns": { response: { campaigns: [] } },
  "GtmService.ListChannels": { response: { channels: [] } },
  "GtmService.ListAssets": { response: { assets: [] } },
  "GtmService.CheckClaims": { response: { findings: [] } },
};
const render = (list: (req: ListItemsRequest) => unknown, over: MockHandlers = {}) =>
  renderGtm(<ReviewView />, { ...reads, ...over, "GtmService.ListItems": (req: unknown) => list(req as ListItemsRequest), "GtmService.GetItem": () => ({ item: held }) }, { path: "/gtm/review" });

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

  it("shows no list when a server does not confirm For me: the items are everyone's", async () => {
    let old = true;
    render((r) => ({ items: r.sendInDoubt ? [held] : [one, two], ...(old ? { forMe: false } : {}) }));
    expect(await screen.findByTestId("gtm-for-me-unavailable")).toHaveTextContent("Can't show only your items right now");
    for (const i of [one, two, held]) expect(screen.queryByRole("button", { name: new RegExp(i.title) })).not.toBeInTheDocument();
    expect(screen.queryByText("Nothing for you to review")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Everyone" }));
    expect(await screen.findByRole("button", { name: /Email two/ })).toBeInTheDocument();
    expect(screen.queryByTestId("gtm-for-me-unavailable")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "For me" }));
    expect(await screen.findByTestId("gtm-for-me-unavailable")).toBeInTheDocument();
    old = false;
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("button", { name: /Email one/ })).toBeInTheDocument();
  });

  it("never asks a server without GetGtmAttention for the sends in doubt, and says they could not be checked", async () => {
    let old = true;
    const asked = vi.fn();
    render(
      (r) => {
        if (r.status === GtmItemStatus.REVIEW) return { items: [one] };
        asked();
        return { items: old ? everything : [held] };
      },
      {
        "GtmService.GetGtmAttention": () => {
          if (old) throw new ConnectError("unknown rpc", Code.Unimplemented);
          return { inReview: 1, sendsInDoubt: 1 };
        },
      },
    );
    expect(await screen.findByRole("button", { name: /Email one/ })).toBeInTheDocument();
    expect(screen.getByTestId("gtm-review-doubt-unavailable")).toHaveTextContent("Couldn't check for emails that may not have gone out");
    expect(screen.queryByText("Did these go out?")).not.toBeInTheDocument();
    expect(asked).not.toHaveBeenCalled();

    old = false;
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("button", { name: /Email held.*Send in doubt/ })).toBeInTheDocument();
    expect(screen.queryByTestId("gtm-review-doubt-unavailable")).not.toBeInTheDocument();
  });

  it("calls no item a send in doubt when an older server answers the list unfiltered, and reads no more of it", async () => {
    const pages: string[] = [];
    render((r) => {
      if (r.status === GtmItemStatus.REVIEW) return { items: [one] };
      pages.push(r.pageToken);
      return { items: everything, nextPageToken: `p${pages.length + 1}` };
    });
    expect(await screen.findByTestId("gtm-review-doubt-unavailable")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Email one/ })).toBeInTheDocument();
    expect(screen.queryByText("Did these go out?")).not.toBeInTheDocument();
    for (const i of everything) expect(screen.queryByRole("button", { name: new RegExp(i.title) })).not.toBeInTheDocument();
    expect(pages).toEqual([""]);
  });
});
