// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Needs response over GtmService (a mock transport): the sent emails
 * whose thread needs a response, across campaigns and every page of the
 * server-filtered list, newest reply first;
 * a row opens the item's dialog; and the empty and error states.
 */

import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GtmCampaignSchema, GtmItemFormat, GtmItemSchema, GtmItemStatus, type GtmItem, type ListItemsRequest } from "@/gen/reliant/v1/gtm_pb";

import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { NeedsResponseView } from "../InboxPage";
import { NEEDS_RESPONSE_PAGE_SIZE, needsResponseItems } from "../needsResponse";

vi.mock("@/lib/toast-manager", () => ({ toast: { success: vi.fn(), warning: vi.fn(), error: vi.fn() } }));

afterEach(() => cleanup());

const at = (iso: string) => timestampFromDate(new Date(iso));
const sent = (id: string, fields: Pick<Partial<GtmItem>, "needsResponse" | "lastInboundAt" | "campaignId" | "sentAt"> = {}) =>
  create(GtmItemSchema, {
    id,
    orgId: TEST_ORG,
    title: `Email ${id}`,
    format: GtmItemFormat.EMAIL,
    status: GtmItemStatus.SENT,
    emailTo: [`${id}@example.com`],
    sentAt: at("2026-11-20T10:00:00Z"),
    revision: 1,
    ...fields,
  });

const older = sent("older", { needsResponse: true, lastInboundAt: at("2026-11-21T09:00:00Z"), campaignId: "c1" });
const newer = sent("newer", { needsResponse: true, lastInboundAt: at("2026-11-23T09:00:00Z"), campaignId: "c2" });
const quiet = sent("quiet", { needsResponse: false, lastInboundAt: at("2026-11-24T09:00:00Z") });

const campaigns = { response: { campaigns: [create(GtmCampaignSchema, { id: "c1", orgId: TEST_ORG, name: "Launch" }), create(GtmCampaignSchema, { id: "c2", orgId: TEST_ORG, name: "Offices" })] } };
const reads = {
  "GtmService.ListCampaigns": campaigns,
  "GtmService.ListChannels": { response: { channels: [] } },
  "GtmService.ListAssets": { response: { assets: [] } },
  "GtmService.CheckClaims": { response: { findings: [] } },
};

describe("needsResponseItems", () => {
  it("keeps only sent items that need a response, newest reply first", () => {
    const unsent = create(GtmItemSchema, { ...older, id: "unsent", status: GtmItemStatus.APPROVED });
    expect(needsResponseItems([older, quiet, newer, unsent]).map((i) => i.id)).toEqual(["newer", "older"]);
  });

  it("breaks a tie on the newest send", () => {
    const a = sent("a", { needsResponse: true, lastInboundAt: at("2026-11-23T09:00:00Z"), sentAt: at("2026-11-19T10:00:00Z") });
    const b = sent("b", { needsResponse: true, lastInboundAt: at("2026-11-23T09:00:00Z"), sentAt: at("2026-11-20T10:00:00Z") });
    expect(needsResponseItems([a, b]).map((i) => i.id)).toEqual(["b", "a"]);
  });
});

describe("NeedsResponseView", () => {
  it("lists every page's sent emails that need a response, newest reply first, with their campaign", async () => {
    const list = vi.fn((req: unknown) => {
      const r = req as ListItemsRequest;
      return r.pageToken === "p2" ? { items: [newer] } : { items: [older, quiet], nextPageToken: "p2" };
    });
    renderGtm(<NeedsResponseView />, { ...reads, "GtmService.ListItems": list }, { path: "/gtm/inbox" });
    const rows = await screen.findByRole("list", { name: "Emails that need a response" });
    await waitFor(() => expect(within(rows).getAllByRole("listitem")).toHaveLength(2));
    const items = within(rows).getAllByRole("listitem");
    expect(items[0]).toHaveTextContent("Email newer");
    expect(items[0]).toHaveTextContent("Offices");
    expect(items[1]).toHaveTextContent("Email older");
    expect(items[1]).toHaveTextContent("Launch");
    expect(screen.queryByText("Email quiet")).not.toBeInTheDocument();
    expect(list.mock.calls.every(([req]) => {
      const r = req as ListItemsRequest;
      return r.status === GtmItemStatus.SENT && r.needsResponse === true;
    })).toBe(true);
  });

  it("includes actionable replies beyond the old five-page scan boundary", async () => {
    const matching = Array.from({ length: NEEDS_RESPONSE_PAGE_SIZE * 5 }, (_, n) => sent(`reply-${n}`, { needsResponse: true }));
    matching.push(newer);
    const unrelated = Array.from({ length: NEEDS_RESPONSE_PAGE_SIZE * 5 }, (_, n) => sent(`quiet-${n}`));
    const list = vi.fn((req: unknown) => {
      const r = req as ListItemsRequest;
      const source = r.needsResponse ? matching : [...unrelated, ...matching];
      const offset = Number(r.pageToken || 0);
      const end = offset + r.pageSize;
      return { items: source.slice(offset, end), nextPageToken: end < source.length ? String(end) : "" };
    });
    renderGtm(<NeedsResponseView />, { ...reads, "GtmService.ListItems": list }, { path: "/gtm/inbox" });
    const rows = await screen.findByRole("list", { name: "Emails that need a response" });
    expect(within(rows).getAllByRole("listitem")).toHaveLength(matching.length);
    expect(within(rows).getAllByRole("listitem")[0]).toHaveTextContent("Email newer");
    expect(list).toHaveBeenCalledTimes(6);
    expect(list.mock.calls.every(([req]) => {
      const r = req as ListItemsRequest;
      return r.needsResponse === true && r.status === GtmItemStatus.SENT && r.pageSize === NEEDS_RESPONSE_PAGE_SIZE;
    })).toBe(true);
  });

  it("opens a row's item in its dialog", async () => {
    renderGtm(
      <NeedsResponseView />,
      {
        ...reads,
        "GtmService.ListItems": { response: { items: [newer] } },
        "GtmService.GetItem": () => ({ item: newer }),
        "GtmService.GetItemThread": { response: { messages: [], canRefresh: false } },
      },
      { path: "/gtm/inbox" },
    );
    fireEvent.click(await screen.findByRole("button", { name: /Email newer/ }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByTestId("gtm-item-outcome")).toBeInTheDocument();
  });

  it("says nothing waits when no sent email needs a response", async () => {
    renderGtm(<NeedsResponseView />, { ...reads, "GtmService.ListItems": { response: { items: [quiet] } } }, { path: "/gtm/inbox" });
    const empty = await screen.findByTestId("gtm-inbox-empty");
    expect(empty).toHaveTextContent("No replies waiting");
    expect(screen.queryByTestId("gtm-inbox-incomplete")).not.toBeInTheDocument();
    expect(screen.queryByRole("list", { name: "Emails that need a response" })).not.toBeInTheDocument();
  });

  it("says when the list could not be read, with Try again", async () => {
    const list = vi.fn(() => {
      throw new ConnectError("boom", Code.Internal);
    });
    renderGtm(<NeedsResponseView />, { ...reads, "GtmService.ListItems": list }, { path: "/gtm/inbox" });
    expect(await screen.findByText("Couldn't load replies")).toBeInTheDocument();
    const calls = list.mock.calls.length;
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(list.mock.calls.length).toBeGreaterThan(calls));
  });

  it("shows no list when any page is not confirmed For me: its items are everyone's", async () => {
    const list = (req: unknown) => ((req as ListItemsRequest).pageToken === "p2" ? { items: [newer], forMe: false } : { items: [older], nextPageToken: "p2" });
    renderGtm(<NeedsResponseView />, { ...reads, "GtmService.ListItems": list }, { path: "/gtm/inbox" });
    expect(await screen.findByTestId("gtm-for-me-unavailable")).toBeInTheDocument();
    expect(screen.queryByRole("list", { name: "Emails that need a response" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Everyone" }));
    expect(await screen.findByRole("button", { name: /Email newer/ })).toBeInTheDocument();
  });
});
