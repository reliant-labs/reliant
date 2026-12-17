// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Events: the list's groups (Suggested, Upcoming, Past; skipped behind
 * the filter), the placement badges, and the drawer's status markers (at the
 * revision on screen; Skip asks why) and people met.
 */

import { create } from "@bufbuild/protobuf";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { GtmEventPlacement, GtmEventSchema, GtmEventStatus, type AddEventContactsRequest, type GtmEvent, type SetEventStatusRequest } from "@/gen/reliant/v1/gtm_events_pb";
import { GtmContactSchema } from "@/gen/reliant/v1/gtm_prospects_pb";

import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { EventsView } from "../EventsPage";
import { eventGroup } from "../model";

vi.mock("@/lib/toast-manager", () => ({ toast: { warning: vi.fn(), error: vi.fn(), info: vi.fn(), success: vi.fn() } }));

beforeEach(() => {
  // Today is March 1, 2026 (only Date is faked; timers stay real).
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(new Date(2026, 2, 1, 12, 0));
});

afterEach(() => {
  vi.useRealTimers();
  cleanup();
  vi.clearAllMocks();
});

const ev = (init: Omit<Partial<GtmEvent>, "$typeName" | "$unknown">) => create(GtmEventSchema, { orgId: TEST_ORG, revision: 3, ...init });
const suggested = ev({ id: "s1", name: "KCD Florida", startsOn: "2026-03-20", endsOn: "2026-03-21", city: "Miami", country: "US", placement: GtmEventPlacement.HOME, audienceFit: 0.82, cfpDeadline: "2026-03-08", status: GtmEventStatus.SUGGESTED });
const registered = ev({ id: "u1", name: "KubeCon NA", startsOn: "2026-04-10", city: "Atlanta", placement: GtmEventPlacement.FLAGSHIP, status: GtmEventStatus.REGISTERED });
const attended = ev({ id: "p1", name: "Miami JS", startsOn: "2026-02-01", online: true, placement: GtmEventPlacement.ONLINE, status: GtmEventStatus.ATTENDED });
const over = ev({ id: "c1", name: "DevOps Days", startsOn: "2026-02-10", endsOn: "2026-02-11", placement: GtmEventPlacement.HIGH_VALUE, status: GtmEventStatus.CONSIDERING });
const skipped = ev({ id: "k1", name: "Far Conf", startsOn: "2026-05-01", status: GtmEventStatus.SKIPPED });

const reads = (extra: Record<string, unknown> = {}) => ({
  "GtmService.ListEvents": { response: { events: [suggested, registered, attended, over, skipped] } },
  "GtmService.GetEvent": (req: unknown) => {
    const id = (req as { id: string }).id;
    return { event: [suggested, registered, attended, over, skipped].find((e) => e.id === id), contacts: [], itemIds: [] };
  },
  ...extra,
});

describe("eventGroup", () => {
  it("sorts by status and whether the event is over", () => {
    expect(eventGroup(suggested, "2026-03-01")).toBe("suggested");
    expect(eventGroup(registered, "2026-03-01")).toBe("upcoming");
    expect(eventGroup(attended, "2026-03-01")).toBe("past");
    expect(eventGroup(over, "2026-03-01")).toBe("past");
    expect(eventGroup(skipped, "2026-03-01")).toBe("skipped");
    // On its last day an event is still upcoming.
    expect(eventGroup(over, "2026-02-11")).toBe("upcoming");
  });
});

describe("EventsView", () => {
  it("groups events Suggested, Upcoming and Past, with placement, fit, the CFP and status; skipped is hidden", async () => {
    renderGtm(<EventsView />, reads(), { path: "/gtm/events" });
    const sug = await screen.findByTestId("gtm-events-suggested");
    const row = within(sug).getByTestId("gtm-event-s1");
    expect(within(row).getByText("KCD Florida")).toBeInTheDocument();
    expect(within(row).getByText("Home")).toBeInTheDocument();
    expect(within(row).getByText("Fit 0.8")).toBeInTheDocument();
    expect(within(row).getByText(/closes in 7 days/)).toBeInTheDocument();
    expect(within(row).getByText("Suggested")).toBeInTheDocument();
    const upcoming = screen.getByTestId("gtm-events-upcoming");
    expect(within(upcoming).getByText("KubeCon NA")).toBeInTheDocument();
    expect(within(upcoming).getByText("Flagship")).toBeInTheDocument();
    const past = screen.getByTestId("gtm-events-past");
    expect(within(past).getByText("Miami JS")).toBeInTheDocument();
    expect(within(past).getByText("DevOps Days")).toBeInTheDocument();
    expect(within(past).getByText("High-value")).toBeInTheDocument();
    expect(within(past).getAllByText("Online").length).toBeGreaterThan(0);
    expect(screen.queryByText("Far Conf")).not.toBeInTheDocument();
  });

  it("shows skipped events when the status filter asks for them", async () => {
    renderGtm(<EventsView />, reads(), { path: `/gtm/events?status=${GtmEventStatus.SKIPPED}` });
    expect(await within(await screen.findByTestId("gtm-events-skipped")).findByText("Far Conf")).toBeInTheDocument();
    expect(screen.queryByText("KCD Florida")).not.toBeInTheDocument();
  });

  it("opens the event named by ?event=, with its add-to-calendar links", async () => {
    renderGtm(<EventsView />, reads(), { path: "/gtm/events?event=s1" });
    const dialog = await screen.findByTestId("gtm-event-dialog");
    expect(await within(dialog).findByText("Download .ics")).toBeInTheDocument();
  });

  it("points an org with no events at Settings › Events and the event-finder template", async () => {
    renderGtm(<EventsView />, { "GtmService.ListEvents": { response: { events: [] } } }, { path: "/gtm/events" });
    expect(await screen.findByText(/Settings › Events, then enable the event-finder workflow template/)).toBeInTheDocument();
  });

  it("marks a status at the revision on screen", async () => {
    const setStatus = vi.fn((req: unknown) => ({ event: { ...(req as object) } }));
    renderGtm(<EventsView />, reads({ "GtmService.SetEventStatus": setStatus }), { path: "/gtm/events" });
    fireEvent.click(await screen.findByTestId("gtm-event-s1"));
    const dialog = await screen.findByTestId("gtm-event-dialog");
    expect(within(dialog).getByText("GTM never registers or pays: mark what you did.")).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("button", { name: "Registered" }));
    await waitFor(() => expect(setStatus).toHaveBeenCalled());
    const req = (setStatus.mock.calls[0] as unknown[])[0] as SetEventStatusRequest;
    expect(req).toMatchObject({ orgId: TEST_ORG, id: "s1", expectedRevision: 3, status: GtmEventStatus.REGISTERED });
  });

  it("asks why before it skips", async () => {
    const setStatus = vi.fn((req: unknown) => ({ event: { ...(req as object) } }));
    renderGtm(<EventsView />, reads({ "GtmService.SetEventStatus": setStatus }), { path: "/gtm/events" });
    fireEvent.click(await screen.findByTestId("gtm-event-u1"));
    const dialog = await screen.findByTestId("gtm-event-dialog");
    // The current status is not offered.
    expect(within(dialog).queryByRole("button", { name: "Registered" })).not.toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("button", { name: "Skip" }));
    expect(setStatus).not.toHaveBeenCalled();
    const skip = within(dialog).getByTestId("gtm-event-skip");
    const confirm = within(skip).getByRole("button", { name: "Skip event" });
    expect(confirm).toBeDisabled();
    fireEvent.change(within(skip).getByRole("textbox"), { target: { value: "Clashes with our launch" } });
    fireEvent.click(confirm);
    await waitFor(() => expect(setStatus).toHaveBeenCalled());
    expect((setStatus.mock.calls[0] as unknown[])[0]).toMatchObject({ id: "u1", expectedRevision: 3, status: GtmEventStatus.SKIPPED, reason: "Clashes with our launch" });
  });

  it("adds a person met from the org's contacts, with a note", async () => {
    const ana = create(GtmContactSchema, { id: "ct-1", orgId: TEST_ORG, name: "Ana Ruiz", email: "ana@acme.example" });
    const add = vi.fn(() => ({ contacts: [] }));
    const list = vi.fn(() => ({ contacts: [ana] }));
    renderGtm(<EventsView />, reads({ "GtmService.ListContacts": list, "GtmService.AddEventContacts": add }), { path: "/gtm/events" });
    fireEvent.click(await screen.findByTestId("gtm-event-p1"));
    const people = await screen.findByTestId("gtm-event-people");
    fireEvent.click(within(people).getByRole("button", { name: "Add person met" }));
    const form = within(people).getByTestId("gtm-event-add-person");
    await within(form).findByRole("option", { name: "Ana Ruiz (ana@acme.example)" });
    fireEvent.change(within(form).getByRole("combobox", { name: "Contact" }), { target: { value: "ct-1" } });
    fireEvent.change(within(form).getByPlaceholderText("What you talked about"), { target: { value: "Runs their platform team" } });
    fireEvent.click(within(form).getByRole("button", { name: "Add" }));
    await waitFor(() => expect(add).toHaveBeenCalled());
    const req = (add.mock.calls[0] as unknown[])[0] as AddEventContactsRequest;
    expect(req.eventId).toBe("p1");
    expect(req.contacts).toHaveLength(1);
    expect(req.contacts[0]).toMatchObject({ contactId: "ct-1", noteMd: "Runs their platform team" });
  });
});
