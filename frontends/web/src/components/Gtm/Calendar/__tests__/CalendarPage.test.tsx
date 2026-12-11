// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Calendar over GtmService (a mock transport): what has a date is on
 * the calendar, a drag is UpdateItem{scheduled_at} on the revision on screen,
 * what is out is pinned, and an item opens the drawer whose claim check runs
 * live on its body. Events are a second read: unmovable all-day chips, a
 * CFP chip, suggestions only when asked for.
 */

import { create } from "@bufbuild/protobuf";
import { timestampDate, timestampFromDate } from "@bufbuild/protobuf/wkt";
import { act, cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { GtmChannelMode, GtmChannelSchema, GtmItemFormat, GtmItemSchema, GtmItemStatus, type ListItemsRequest, type ListItemsResponse, type UpdateItemRequest } from "@/gen/reliant/v1/gtm_pb";
import { GtmEventSchema, GtmEventStatus, type ListEventsRequest } from "@/gen/reliant/v1/gtm_events_pb";
import { gtmServiceKeys } from "@/hooks/gtm-service-hooks_gen";
import { keyNamesOrg } from "@/lib/orgScope";

import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { eventChips, eventIdOfChip, GtmCalendarView, visibleRange } from "../CalendarPage";

vi.mock("@/lib/toast-manager", () => ({ toast: { warning: vi.fn(), error: vi.fn(), info: vi.fn() } }));

const NEW_DAY = new Date(2026, 10, 20, 9, 0);

// The grid, drag and keyboard moves are forge-ui calendar's own; a stand-in
// draws each item and reports a move the way it does (onMove(id, date)).
vi.mock("@/components/forge-ui/calendar", () => ({
  default: ({
    items,
    onMove,
    onItemClick,
  }: {
    items: { id: string; title: string; movable?: boolean }[];
    onMove: (id: string, date: Date) => void;
    onItemClick: (item: { id: string }) => void;
  }) => (
    <ul>
      {items.map((item) => (
        <li key={item.id} data-movable={String(item.movable !== false)} data-testid={`chip-${item.id}`}>
          <button type="button" onClick={() => onItemClick(item)}>
            {item.title}
          </button>
          <button type="button" onClick={() => onMove(item.id, NEW_DAY)}>{`move ${item.title}`}</button>
        </li>
      ))}
    </ul>
  ),
}));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

const when = timestampFromDate(new Date(2026, 10, 18, 9, 0));
const post = create(GtmItemSchema, { id: "item-1", orgId: TEST_ORG, format: GtmItemFormat.SHORT_POST, channelId: "ch-x", title: "Show HN post", bodyMd: "Deploy in one command.", status: GtmItemStatus.REVIEW, scheduledAt: when, revision: 4 });
const sent = create(GtmItemSchema, { id: "item-2", orgId: TEST_ORG, format: GtmItemFormat.EMAIL, channelId: "ch-email", title: "Invite", status: GtmItemStatus.SENT, scheduledAt: when, revision: 9 });
const undated = create(GtmItemSchema, { id: "item-3", orgId: TEST_ORG, format: GtmItemFormat.LONG_POST, title: "Someday post", status: GtmItemStatus.DRAFT, revision: 1 });

const xChannel = create(GtmChannelSchema, { id: "ch-x", orgId: TEST_ORG, key: "x", name: "X", mode: GtmChannelMode.MANUAL });
const emailChannel = create(GtmChannelSchema, { id: "ch-email", orgId: TEST_ORG, key: "email", name: "Email", mode: GtmChannelMode.INTEGRATED, integrationKind: "gmail" });

const reads = {
  "GtmService.ListChannels": { response: { channels: [xChannel, emailChannel] } },
  "GtmService.ListAssets": { response: { assets: [] } },
  "GtmService.ListItems": { response: { items: [post, sent, undated] } },
  "GtmService.ListCampaigns": { response: { campaigns: [] } },
  "GtmService.CheckClaims": { response: { findings: [] } },
  "GtmService.ListEvents": { response: { events: [] } },
};

describe("GtmCalendarView", () => {
  it("draws what has a date and pins what is out", async () => {
    renderGtm(<GtmCalendarView />, reads, { path: "/gtm/calendar" });
    expect(await screen.findByRole("button", { name: "Show HN post" })).toBeInTheDocument();
    expect(screen.getByTestId("chip-item-1")).toHaveAttribute("data-movable", "true");
    expect(screen.getByTestId("chip-item-2")).toHaveAttribute("data-movable", "false");
    expect(screen.getByRole("button", { name: "Email: Invite" })).toBeInTheDocument();
    expect(screen.queryByText("Someday post")).not.toBeInTheDocument();
    // Ask the agent sits in the header: a chat with the calendar's prompt waiting (shared/AskAgentButton).
    expect(screen.getByRole("button", { name: "Ask the agent" })).toBeInTheDocument();
    // One element per test id: the page's own wrapper is gtm-calendar (GtmShell), the grid gtm-calendar-grid.
    expect(screen.getAllByTestId("gtm-calendar-grid")).toHaveLength(1);
  });

  it("asks only for the visible month's whole weeks, then the week's", async () => {
    const list = vi.fn(() => ({ items: [post] }));
    renderGtm(<GtmCalendarView />, { ...reads, "GtmService.ListItems": list }, { path: "/gtm/calendar" });
    await screen.findByRole("button", { name: "Show HN post" });
    const req = (list.mock.calls[0] as unknown[])[0] as ListItemsRequest;
    const { from, to } = visibleRange(new Date(), "month");
    expect(timestampDate(req.scheduledFrom!).getTime()).toBe(from.getTime());
    expect(timestampDate(req.scheduledTo!).getTime()).toBe(to.getTime());
    expect(from.getDay()).toBe(0);
  });

  it("knows a month's grid and a week's range", () => {
    // November 2026 starts on a Sunday and ends on a Monday: five weeks, Nov 1 – Dec 6.
    expect(visibleRange(new Date(2026, 10, 18), "month")).toEqual({ from: new Date(2026, 10, 1), to: new Date(2026, 11, 6) });
    expect(visibleRange(new Date(2026, 10, 18), "week")).toEqual({ from: new Date(2026, 10, 15), to: new Date(2026, 10, 22) });
  });

  it("reads as an agenda on a phone: each day with its items' times, titles and channels", async () => {
    const realMatchMedia = window.matchMedia;
    window.matchMedia = ((query: string) => ({ matches: query.includes("max-width"), media: query, addEventListener: () => {}, removeEventListener: () => {} })) as never;
    // The page anchors on today: pin the clock so the fixture's month is the
    // one shown, whenever the test runs (only Date is faked; timers stay real).
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date(2026, 10, 18, 12, 0));
    try {
      const onDay = (d: number, h: number) => timestampFromDate(new Date(2026, 10, d, h, 0));
      const a = create(GtmItemSchema, { ...post, scheduledAt: onDay(3, 9) });
      const b = create(GtmItemSchema, { ...sent, scheduledAt: onDay(3, 14) });
      renderGtm(<GtmCalendarView />, { ...reads, "GtmService.ListItems": { response: { items: [a, b] } } }, { path: "/gtm/calendar" });
      const agenda = await screen.findByTestId("gtm-calendar-agenda");
      expect(screen.queryByTestId("gtm-calendar-grid")).not.toBeInTheDocument();
      expect(within(agenda).getByRole("button", { name: /Show HN post/ })).toBeInTheDocument();
      expect(within(agenda).getByRole("button", { name: /Email: Invite/ })).toBeInTheDocument();
      expect(within(agenda).getAllByRole("heading", { level: 3 })).toHaveLength(1);
      fireEvent.click(within(agenda).getByRole("button", { name: /Show HN post/ }));
      expect(await screen.findByTestId("gtm-item-dialog")).toBeInTheDocument();
    } finally {
      vi.useRealTimers();
      window.matchMedia = realMatchMedia;
    }
  });

  it("reschedules on a drag, on the revision on screen", async () => {
    const update = vi.fn((req: unknown) => ({ item: { ...post, scheduledAt: (req as UpdateItemRequest).scheduledAt } }));
    renderGtm(<GtmCalendarView />, { ...reads, "GtmService.UpdateItem": update }, { path: "/gtm/calendar" });
    fireEvent.click(await screen.findByRole("button", { name: "move Show HN post" }));
    await waitFor(() => expect(update).toHaveBeenCalled());
    const req = update.mock.calls[0]![0] as UpdateItemRequest;
    expect(req).toEqual(expect.objectContaining({ orgId: TEST_ORG, id: "item-1", expectedRevision: 4 }));
    expect(timestampDate(req.scheduledAt!).getTime()).toBe(NEW_DAY.getTime());
    expect(req.status).toBeUndefined();
  });

  // A refused move puts back only the moved chip: a change another read made
  // to the cached lists while the move was in flight is kept, never
  // overwritten by a snapshot taken before it.
  it("puts back only the refused move, keeping what changed meanwhile", async () => {
    // The first read answers at once; every re-read waits until the test has
    // looked at the cache, so what the rollback itself wrote is what is seen.
    let listCalls = 0;
    let release!: () => void;
    const released = new Promise<void>((resolve) => (release = resolve));
    const list = vi.fn(async () => {
      if (listCalls++ > 0) await released;
      return { items: [post, sent, undated] };
    });
    let refuse!: () => void;
    const refused = new Promise<void>((resolve) => (refuse = resolve));
    const update = vi.fn(async () => {
      await refused;
      throw new ConnectError("revision moved", Code.Aborted);
    });
    const { queryClient } = renderGtm(<GtmCalendarView />, { ...reads, "GtmService.ListItems": list, "GtmService.UpdateItem": update }, { path: "/gtm/calendar" });
    await screen.findByRole("button", { name: "move Show HN post" });
    queryClient.setQueryDefaults(gtmServiceKeys.listItems.all, { gcTime: Infinity });
    const otherOrgItem = create(GtmItemSchema, { ...post, orgId: "other-org", scheduledAt: timestampFromDate(new Date(2026, 10, 10)) });
    const otherOrgKey = [...gtmServiceKeys.listItems.all, { orgId: "other-org" }];
    const mixedKey = [...gtmServiceKeys.listItems.all, { orgId: TEST_ORG, pageToken: "mixed" }];
    // Check both boundaries: a different org's query is untouched even if it
    // holds our row, and a mismatched row in our org's query is untouched too.
    const otherOrgData = { items: [otherOrgItem, post] } as ListItemsResponse;
    const mixedData = { items: [otherOrgItem] } as ListItemsResponse;
    queryClient.setQueryData(otherOrgKey, otherOrgData);
    queryClient.setQueryData(mixedKey, mixedData);
    fireEvent.click(await screen.findByRole("button", { name: "move Show HN post" }));
    await waitFor(() => expect(update).toHaveBeenCalled());
    const cached = (id: string) =>
      queryClient.getQueriesData<ListItemsResponse>({ queryKey: gtmServiceKeys.listItems.all })
        .filter(([key]) => keyNamesOrg(key, TEST_ORG))
        .flatMap(([, d]) => d?.items ?? []).find((i) => i.orgId === TEST_ORG && i.id === id);
    const expectOtherOrgUnchanged = () => {
      expect(queryClient.getQueryData(otherOrgKey)).toEqual(otherOrgData);
      expect(queryClient.getQueryData(mixedKey)).toEqual(mixedData);
    };
    expectOtherOrgUnchanged();
    expect(timestampDate(cached("item-1")!.scheduledAt!).getTime()).toBe(NEW_DAY.getTime());

    // Meanwhile another write lands in the cached list: item-2 is renamed.
    queryClient.setQueriesData<ListItemsResponse>({ queryKey: gtmServiceKeys.listItems.all }, (old) =>
      old ? { ...old, items: old.items.map((i) => (i.id === "item-2" ? { ...i, title: "Invite v2" } : i)) } : old,
    );
    refuse();

    await waitFor(() => expect(timestampDate(cached("item-1")!.scheduledAt!).getTime()).toBe(timestampDate(when).getTime()));
    expect(cached("item-2")!.title, "the rollback leaves the intervening change").toBe("Invite v2");
    expectOtherOrgUnchanged();
    release();
  });

  it("filters by channel and by format", async () => {
    renderGtm(<GtmCalendarView />, reads, { path: "/gtm/calendar?channel=ch-x", routePath: "/gtm/calendar" });
    expect(await screen.findByRole("button", { name: "Show HN post" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Email: Invite" })).not.toBeInTheDocument();
    cleanup();
    renderGtm(<GtmCalendarView />, reads, { path: `/gtm/calendar?format=${GtmItemFormat.EMAIL}`, routePath: "/gtm/calendar" });
    expect(await screen.findByRole("button", { name: "Email: Invite" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Show HN post" })).not.toBeInTheDocument();
  });

  it("does not move what is out", async () => {
    const update = vi.fn(() => ({}));
    renderGtm(<GtmCalendarView />, { ...reads, "GtmService.UpdateItem": update }, { path: "/gtm/calendar" });
    fireEvent.click(await screen.findByRole("button", { name: "move Email: Invite" }));
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(update).not.toHaveBeenCalled();
  });

  it("opens an item with its claim check run live on the body", async () => {
    const check = vi.fn(() => ({ findings: [] }));
    renderGtm(<GtmCalendarView />, { ...reads, "GtmService.CheckClaims": check }, { path: "/gtm/calendar" });
    fireEvent.click(await screen.findByRole("button", { name: "Show HN post" }));
    expect(await screen.findByTestId("gtm-item-dialog")).toBeInTheDocument();
    await waitFor(() => expect(check).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, text: "Deploy in one command." })));
  });
});

describe("the calendar's events", () => {
  const kcd = create(GtmEventSchema, { id: "ev-1", orgId: TEST_ORG, name: "KCD Florida", startsOn: "2026-11-12", endsOn: "2026-11-13", cfpDeadline: "2026-11-02", status: GtmEventStatus.REGISTERED, revision: 2 });
  const suggestion = create(GtmEventSchema, { id: "ev-2", orgId: TEST_ORG, name: "Maybe Conf", startsOn: "2026-11-20", status: GtmEventStatus.SUGGESTED, revision: 1 });
  const skipped = create(GtmEventSchema, { id: "ev-3", orgId: TEST_ORG, name: "Skipped Conf", startsOn: "2026-11-21", status: GtmEventStatus.SKIPPED, revision: 1 });
  const withEvents = { ...reads, "GtmService.ListEvents": { response: { events: [kcd, suggestion, skipped] } }, "GtmService.GetEvent": { response: { event: kcd, contacts: [], itemIds: [] } } };

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date(2026, 10, 18, 12, 0));
  });
  afterEach(() => vi.useRealTimers());

  it("makes a chip per day of a multi-day event, clipped to the range, and one for its CFP", () => {
    const chips = eventChips([kcd], "2026-11-01", "2026-12-06");
    expect(chips.map((c) => c.id)).toEqual(["event:ev-1:2026-11-12", "event:ev-1:2026-11-13", "cfp:ev-1"]);
    expect(chips.every((c) => c.movable === false)).toBe(true);
    expect(chips[2]).toMatchObject({ title: "CFP: KCD Florida", date: "2026-11-02" });
    expect(eventChips([kcd], "2026-11-13", "2026-11-20").map((c) => c.id)).toEqual(["event:ev-1:2026-11-13"]);
    expect(eventIdOfChip("event:ev-1:2026-11-12")).toBe("ev-1");
    expect(eventIdOfChip("cfp:ev-1")).toBe("ev-1");
    expect(eventIdOfChip("item-1")).toBeNull();
  });

  it("reads the visible days' events and draws them unmovable beside the items", async () => {
    const list = vi.fn(() => ({ events: [kcd] }));
    renderGtm(<GtmCalendarView />, { ...withEvents, "GtmService.ListEvents": list }, { path: "/gtm/calendar" });
    expect(await screen.findByTestId("chip-event:ev-1:2026-11-12")).toHaveAttribute("data-movable", "false");
    expect(screen.getByTestId("chip-event:ev-1:2026-11-13")).toHaveAttribute("data-movable", "false");
    expect(within(screen.getByTestId("chip-cfp:ev-1")).getByRole("button", { name: "CFP: KCD Florida" })).toBeInTheDocument();
    expect(screen.getByTestId("chip-item-1")).toHaveAttribute("data-movable", "true");
    const req = (list.mock.calls[0] as unknown[])[0] as ListEventsRequest;
    expect(req).toMatchObject({ orgId: TEST_ORG, from: "2026-11-01", to: "2026-12-06" });
  });

  it("pages both event dates and CFP candidates, including a later conference's deadline exactly once", async () => {
    const later = create(GtmEventSchema, { ...kcd, id: "later", name: "March Conf", startsOn: "2027-03-10", endsOn: "2027-03-11", cfpDeadline: "2026-11-04" });
    const old = create(GtmEventSchema, { ...later, id: "old", name: "Old deadline", cfpDeadline: "2026-10-01" });
    const list = vi.fn((input: unknown) => {
      const req = input as ListEventsRequest;
      if (req.cfpBefore) {
        expect(req.from).toBe("");
        expect(req.to).toBe("");
        expect(req.cfpBefore).toBe("2026-12-06");
        return req.pageToken ? { events: [later, kcd] } : { events: [old], nextPageToken: "cfp-page-2" };
      }
      expect(req).toMatchObject({ from: "2026-11-01", to: "2026-12-06" });
      return req.pageToken ? { events: [kcd] } : { events: [], nextPageToken: "events-page-2" };
    });
    renderGtm(<GtmCalendarView />, { ...withEvents, "GtmService.ListEvents": list }, { path: "/gtm/calendar" });
    expect(await screen.findByRole("button", { name: "CFP: March Conf" })).toBeInTheDocument();
    expect(await screen.findByTestId("chip-event:ev-1:2026-11-12")).toBeInTheDocument();
    expect(screen.getAllByTestId("chip-cfp:ev-1")).toHaveLength(1);
    expect(screen.queryByRole("button", { name: "March Conf" })).not.toBeInTheDocument();
    expect(screen.queryByText("CFP: Old deadline")).not.toBeInTheDocument();
    expect(list).toHaveBeenCalledWith(expect.objectContaining({ pageToken: "cfp-page-2" }));
    expect(list).toHaveBeenCalledWith(expect.objectContaining({ pageToken: "events-page-2" }));
  });

  it.each(["events", "CFPs"] as const)("stops paging %s after the retry budget and allows an explicit retry", async (listing) => {
    let failing = true;
    const list = vi.fn((input: unknown) => {
      const req = input as ListEventsRequest;
      if (!!req.cfpBefore !== (listing === "CFPs")) return { events: [] };
      if (!req.pageToken) return { events: [kcd], nextPageToken: "page-2" };
      if (failing) throw new ConnectError("down", Code.Unavailable);
      return { events: [suggestion] };
    });
    // renderGtm configures retry: false: one failed request exhausts the budget.
    renderGtm(<GtmCalendarView />, { ...withEvents, "GtmService.ListEvents": list }, { path: "/gtm/calendar" });
    const retry = await screen.findByRole("button", { name: `Retry ${listing}` });
    expect(screen.getByTestId("chip-event:ev-1:2026-11-12")).toBeInTheDocument();
    const pageRequests = () => list.mock.calls.filter(([input]) => (input as ListEventsRequest).pageToken);
    expect(pageRequests()).toHaveLength(1);
    vi.useFakeTimers();
    try {
      // Leave the calendar mounted well beyond another automatic retry cycle.
      await act(async () => { await vi.advanceTimersByTimeAsync(10_000); });
      expect(pageRequests()).toHaveLength(1);
      failing = false;
      fireEvent.click(retry);
      await act(async () => { await vi.advanceTimersByTimeAsync(100); });
      expect(pageRequests()).toHaveLength(2);
      expect(screen.queryByRole("button", { name: `Retry ${listing}` })).not.toBeInTheDocument();
      expect(screen.getByTestId("chip-event:ev-1:2026-11-12")).toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it("shows events and CFPs in the phone agenda, opens either drawer, and toggles suggestions", async () => {
    const realMatchMedia = window.matchMedia;
    window.matchMedia = ((query: string) => ({ matches: query.includes("max-width"), media: query, addEventListener: () => {}, removeEventListener: () => {} })) as never;
    try {
      renderGtm(<GtmCalendarView />, { ...withEvents, "GtmService.ListItems": { response: { items: [] } } }, { path: "/gtm/calendar" });
      const agenda = await screen.findByTestId("gtm-calendar-agenda");
      const cfp = await within(agenda).findByRole("button", { name: /CFP: KCD Florida/ });
      expect(within(agenda).getAllByRole("button", { name: /^KCD Florida/ })).toHaveLength(2);
      expect(within(agenda).getAllByRole("heading", { level: 3 })).toHaveLength(3);
      expect(within(agenda).queryByText(/Nothing scheduled/)).not.toBeInTheDocument();
      expect(within(agenda).queryByText("Maybe Conf")).not.toBeInTheDocument();
      expect(within(agenda).queryByText("Skipped Conf")).not.toBeInTheDocument();
      fireEvent.click(cfp);
      expect(await screen.findByTestId("gtm-event-dialog")).toBeInTheDocument();
      fireEvent.click(screen.getByRole("button", { name: "Close dialog" }));
      await waitFor(() => expect(screen.queryByTestId("gtm-event-dialog")).not.toBeInTheDocument());
      fireEvent.click(within(agenda).getAllByRole("button", { name: /^KCD Florida/ })[0]!);
      expect(await screen.findByTestId("gtm-event-dialog")).toBeInTheDocument();
      fireEvent.click(screen.getByRole("button", { name: "Close dialog" }));
      fireEvent.click(screen.getByRole("switch", { name: "Show suggestions" }));
      expect(await within(agenda).findByRole("button", { name: /Maybe Conf/ })).toBeInTheDocument();
      expect(within(agenda).getByRole("button", { name: /Skipped Conf/ })).toBeInTheDocument();
      fireEvent.click(screen.getByRole("switch", { name: "Show suggestions" }));
      await waitFor(() => expect(within(agenda).queryByText("Maybe Conf")).not.toBeInTheDocument());
    } finally {
      window.matchMedia = realMatchMedia;
    }
  });

  it("hides suggestions and skipped events until Show suggestions is on", async () => {
    renderGtm(<GtmCalendarView />, withEvents, { path: "/gtm/calendar" });
    await screen.findByTestId("chip-event:ev-1:2026-11-12");
    expect(screen.queryByText("Maybe Conf")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("switch", { name: "Show suggestions" }));
    expect(await screen.findByRole("button", { name: "Maybe Conf" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Skipped Conf" })).toBeInTheDocument();
  });

  it("opens the event drawer from an event chip, and keeps the items when the events read fails", async () => {
    renderGtm(<GtmCalendarView />, withEvents, { path: "/gtm/calendar" });
    fireEvent.click(await screen.findByRole("button", { name: "CFP: KCD Florida" }));
    expect(await screen.findByTestId("gtm-event-dialog")).toBeInTheDocument();
    cleanup();
    renderGtm(<GtmCalendarView />, { ...reads, "GtmService.ListEvents": () => { throw new ConnectError("down", Code.Unavailable); } }, { path: "/gtm/calendar" });
    expect(await screen.findByRole("button", { name: "Show HN post" })).toBeInTheDocument();
    expect(await screen.findByTestId("gtm-calendar-events-error")).toBeInTheDocument();
  });
});
