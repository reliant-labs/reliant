// Copyright (c) 2026 Reliant Labs

/**
 * GTM › In review over GtmService (a mock transport): every page of the items
 * in review, the sends whose outcome is unknown above them, a row opening its
 * item's dialog, the filters, the empty and error states, and API servers
 * older than the page.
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

  describe("filters", () => {
    const inReview = (id: string, format: GtmItemFormat, campaignId = "", channelId = "") =>
      create(GtmItemSchema, { id, orgId: TEST_ORG, title: `Item ${id}`, format, status: GtmItemStatus.REVIEW, campaignId, channelId, revision: 1 });
    const items = [
      inReview("post", GtmItemFormat.LONG_POST, "launch", "blog"),
      inReview("cold", GtmItemFormat.COLD_OUTREACH, "launch"),
      inReview("cold-2", GtmItemFormat.COLD_OUTREACH, "outbound"),
      inReview("loose", GtmItemFormat.SHORT_POST),
    ];
    const names = {
      "GtmService.ListCampaigns": { response: { campaigns: [{ id: "outbound", name: "Outbound" }, { id: "launch", name: "Launch" }] } },
      "GtmService.ListChannels": { response: { channels: [{ id: "blog", name: "Blog" }] } },
    };
    const renderAt = (path: string, list = items) =>
      renderGtm(<ReviewView />, { ...reads, ...names, "GtmService.ListItems": (req: unknown) => ({ items: (req as ListItemsRequest).sendInDoubt ? [held] : list }) }, { path });
    const options = (label: string) => within(screen.getByLabelText(label)).getAllByRole("option").map((o) => o.textContent);
    const listed = () => within(screen.getByTestId("gtm-review-list")).getAllByRole("button").map((b) => /Item [\w-]+?(?=Launch|Outbound|No campaign)/.exec(b.textContent ?? "")?.[0]);

    it("offers the types, campaigns and channels in review, each with how many the other filters leave", async () => {
      renderAt("/gtm/review");
      await screen.findByRole("option", { name: "Launch (2)" });
      expect(options("Type")).toEqual(["All types", "Short post (1)", "Long post (1)", "Cold outreach (2)"]);
      expect(options("Campaign")).toEqual(["All campaigns", "Launch (2)", "Outbound (1)", "No campaign (1)"]);
      expect(options("Channel")).toEqual(["All channels", "Blog (1)", "No channel (3)"]);

      fireEvent.change(screen.getByLabelText("Type"), { target: { value: String(GtmItemFormat.COLD_OUTREACH) } });
      await waitFor(() => expect(options("Campaign")).toEqual(["All campaigns", "Launch (1)", "Outbound (1)", "No campaign (0)"]));
      expect(options("Type")).toEqual(["All types", "Short post (1)", "Long post (1)", "Cold outreach (2)"]);
    });

    it("narrows by every filter at once, in the URL beside Everyone, and never hides a send in doubt", async () => {
      const { router } = renderAt("/gtm/review?show=everyone");
      await screen.findByRole("option", { name: "Launch (2)" });
      fireEvent.change(screen.getByLabelText("Type"), { target: { value: String(GtmItemFormat.COLD_OUTREACH) } });
      await waitFor(() => expect(listed()).toEqual(["Item cold", "Item cold-2"]));
      fireEvent.change(screen.getByLabelText("Campaign"), { target: { value: "launch" } });
      await waitFor(() => expect(listed()).toEqual(["Item cold"]));
      expect(router.state.location.search).toEqual({ show: "everyone", format: String(GtmItemFormat.COLD_OUTREACH), campaign: "launch" });
      expect(screen.getByRole("button", { name: /Email held.*Send in doubt/ })).toBeInTheDocument();

      fireEvent.click(screen.getByRole("button", { name: "Clear filters (2)" }));
      await waitFor(() => expect(listed()).toHaveLength(4));
      expect(router.state.location.search).toEqual({ show: "everyone" });
    });

    it("reads a bookmarked filter, and keeps one no longer in review selected, with a way out", async () => {
      renderAt(`/gtm/review?format=${GtmItemFormat.VIDEO}`);
      expect(await screen.findByTestId("gtm-review-no-match")).toHaveTextContent("4 in review are hidden.");
      expect(screen.getByLabelText("Type")).toHaveDisplayValue("Video (0)");
      fireEvent.click(screen.getByRole("button", { name: "Show all" }));
      await waitFor(() => expect(listed()).toHaveLength(4));
    });

    it.each([false, true])("keeps bookmarked zero-count filters clearable with no review items (sends in doubt: %s)", async (hasDoubt) => {
      const { router } = renderGtm(<ReviewView />, {
        ...reads,
        ...names,
        "GtmService.ListItems": (req: unknown) => ({ items: (req as ListItemsRequest).sendInDoubt && hasDoubt ? [held] : [] }),
      }, { path: `/gtm/review?show=everyone&format=${GtmItemFormat.VIDEO}&campaign=launch&channel=blog` });
      await screen.findByRole("button", { name: "Clear filters (3)" });
      expect(screen.getByLabelText("Type")).toHaveDisplayValue("Video (0)");
      expect(screen.getByLabelText("Campaign")).toHaveDisplayValue("Launch (0)");
      expect(screen.getByLabelText("Channel")).toHaveDisplayValue("Blog (0)");
      if (hasDoubt) expect(screen.getByRole("button", { name: /Email held.*Send in doubt/ })).toBeInTheDocument();
      else expect(screen.getByTestId("gtm-review-empty")).toBeInTheDocument();

      fireEvent.click(screen.getByRole("button", { name: "Clear filters (3)" }));
      await waitFor(() => expect(router.state.location.search).toEqual({ show: "everyone" }));
      expect(screen.queryByRole("group", { name: "Filter what's in review" })).not.toBeInTheDocument();
      if (hasDoubt) expect(screen.getByRole("button", { name: /Email held.*Send in doubt/ })).toBeInTheDocument();
    });

    it("keeps the selection at zero after approving the final review item", async () => {
      let item = items[0]!;
      const update = vi.fn(() => {
        item = create(GtmItemSchema, { ...item, status: GtmItemStatus.APPROVED, revision: item.revision + 1 });
        return { item };
      });
      const { router } = renderGtm(<ReviewView />, {
        ...reads,
        ...names,
        "GtmService.ListItems": (req: unknown) => ({ items: (req as ListItemsRequest).sendInDoubt || item.status !== GtmItemStatus.REVIEW ? [] : [item] }),
        "GtmService.GetItem": () => ({ item }),
        "GtmService.UpdateItem": update,
      }, { path: `/gtm/review?format=${GtmItemFormat.LONG_POST}` });
      fireEvent.click(await screen.findByRole("button", { name: /Item post/ }));
      fireEvent.click(await screen.findByRole("button", { name: "Approve: Item post" }));
      fireEvent.click(await screen.findByRole("button", { name: "Approve" }));
      await waitFor(() => expect(update).toHaveBeenCalled());
      await screen.findByTestId("gtm-review-empty");
      fireEvent.click(screen.getByRole("button", { name: "Close dialog" }));
      expect(screen.getByLabelText("Type")).toHaveDisplayValue("Long post (0)");
      fireEvent.click(screen.getByRole("button", { name: "Clear filters (1)" }));
      await waitFor(() => expect(router.state.location.search).toEqual({}));
      expect(screen.queryByRole("group", { name: "Filter what's in review" })).not.toBeInTheDocument();
    });

    it("draws no filter when there is one thing to pick", async () => {
      renderAt("/gtm/review", [items[1]!]);
      await screen.findByRole("button", { name: /Item cold/ });
      expect(screen.queryByRole("group", { name: "Filter what's in review" })).not.toBeInTheDocument();
    });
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
