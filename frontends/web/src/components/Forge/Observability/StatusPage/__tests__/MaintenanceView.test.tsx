// Copyright (c) 2026 Reliant Labs

/**
 * Maintenance windows on the Uptime & Status page, against the in-memory
 * StatusService (statusFake.ts) on the wire: what the page sends (each write
 * names maintenance_id and the window's revision, never incident_id) and
 * what it shows. Scheduling drafts a window; publishing its first update is a
 * publisher's (can_publish) and makes it public; a draft window is changed
 * with status:write, a published one only with what publishing needs (the
 * server's console_session_required is said); a window is cancelled before it
 * starts, and one that started meanwhile is offered "End now"; a revision
 * conflict keeps what the person wrote; a component under maintenance is
 * labelled with a link to its window.
 */

import { useState, type ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { timestampFromMs, timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";

import { StatusComponentState, StatusIncidentStatus, StatusMaintenanceStatus, StatusUpdateState } from "@/gen/controlplane/services/status/v1/status_pb";
import { mockTransport, renderWithTransport } from "@/lib/test-utils";

import { ObsReadOnlyProvider } from "../../obsReadOnly";
import { StatusPageView, type StatusPageHrefs } from "../StatusPageView";
import { fromLocalInput, toLocalInput } from "../statusModel";
import { fakeIncident, fakeMaintenance, HOUR, NOW, statusFake } from "./statusFake";

vi.mock("@/components/forge-ui/link", () => ({
  default: ({ href, children, className, ...rest }: { href: string; children: ReactNode; className?: string }) => (
    <a href={href} className={className} {...rest}>
      {children}
    </a>
  ),
}));

const HREFS: StatusPageHrefs = {
  incident: (id) => `/forge/p/shop/observability/status-page?env=prod&incident=${id}`,
  maintenance: (id) => `/forge/p/shop/observability/status-page?env=prod&maintenance=${id}`,
  list: "/forge/p/shop/observability/status-page?env=prod",
  dashboards: "/forge/p/shop/observability/dashboards?env=prod",
  domains: "/forge/p/shop/domains?env=prod",
};

/** The page as the console mounts it, with a control that switches the environment and keeps the URL's window. */
function Harness({ initialMaintenance }: { initialMaintenance?: string }) {
  const [maintenanceId, setMaintenanceId] = useState(initialMaintenance);
  const [environmentId, setEnvironmentId] = useState("env-prod");
  return (
    <>
      <button type="button" onClick={() => setEnvironmentId("env-staging")}>
        Switch to staging
      </button>
      <StatusPageView
        environmentId={environmentId}
        envName={environmentId === "env-prod" ? "prod" : "staging"}
        maintenanceId={maintenanceId}
        includeResolved={false}
        onIncludeResolved={() => {}}
        onOpened={() => {}}
        onScheduled={(maintenance) => setMaintenanceId(maintenance.id)}
        hrefs={HREFS}
      />
    </>
  );
}

function mount(fake: ReturnType<typeof statusFake>, ui: ReactNode = <Harness />) {
  return renderWithTransport(<>{ui}</>, { transport: mockTransport(fake.handlers) });
}

/** A published window: its first update published by a person, its alerts silenced. */
const published = (overrides: Parameters<typeof fakeMaintenance>[0] = {}) => {
  const base = fakeMaintenance(overrides);
  return fakeMaintenance({
    publishedAt: timestampFromMs(NOW - HOUR),
    public: true,
    silenceId: "sil-1",
    updates: base.updates.map((update) => ({ ...update, state: StatusUpdateState.PUBLISHED, publishedAt: timestampFromMs(NOW - HOUR), authorKind: "person", authorEmail: "maya@example.com" })),
    ...overrides,
  });
};

const ms = (ts: Timestamp | undefined) => (ts ? timestampMs(ts) : null);

// The page checks times against the reader's clock (windowProblem): it reads the fake server's.
beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

describe("the maintenance card", () => {
  it("lists windows in progress and scheduled, drafts included, and labels a component under maintenance with a link to its window", async () => {
    const running = published({ id: "sm-run", title: "Moving order tracking", componentIds: ["storefront"], startsAt: timestampFromMs(NOW - HOUR), endsAt: timestampFromMs(NOW + HOUR) });
    const fake = statusFake({ incidents: [], maintenance: [running, fakeMaintenance()] });
    mount(fake);
    const inProgress = await screen.findByTestId("status-maintenance-group-in-progress");
    expect(within(inProgress).getByTestId("status-maintenance-sm-run")).toHaveTextContent("Moving order tracking");
    expect(within(inProgress).getByTestId("status-maintenance-sm-run")).toHaveTextContent("In progress");
    const scheduled = screen.getByTestId("status-maintenance-group-scheduled");
    expect(within(scheduled).getByTestId("status-maintenance-sm-1")).toHaveTextContent("Upgrading the checkout database");
    expect(within(scheduled).getByTestId("status-maintenance-sm-1")).toHaveTextContent("Draft");
    expect(within(scheduled).getByTestId("status-maintenance-sm-1")).toHaveTextContent("1 draft to publish");
    // Below sm the When column is hidden and the window's times stack under its name.
    const stacked = within(scheduled).getByTestId("status-maintenance-when-stacked");
    expect(stacked).toHaveClass("sm:hidden");
    const when = within(within(scheduled).getByTestId("status-maintenance-sm-1")).getAllByRole("cell")[2];
    expect(when).toHaveClass("hidden", "sm:table-cell");
    expect(stacked.textContent).toBe(when.textContent);
    expect(screen.getByRole("columnheader", { name: "When" })).toHaveClass("hidden", "sm:table-cell");

    const storefront = screen.getByTestId("status-component-storefront");
    expect(within(storefront).getAllByRole("cell").map((cell) => cell.textContent)).toEqual(["StorefrontMeasured: Operational", "Operational", "MaintenanceUnder maintenance"]);
    expect(screen.getByTestId("status-under-maintenance-storefront")).toHaveAttribute("href", HREFS.maintenance("sm-run"));
    // A draft window covers nothing on the page.
    expect(screen.queryByTestId("status-under-maintenance-checkout")).toBeNull();
  });

  it("shows a person's override, not the window, on a component both cover", async () => {
    const running = published({ id: "sm-run", startsAt: timestampFromMs(NOW - HOUR), endsAt: timestampFromMs(NOW + HOUR) });
    const overriding = fakeIncident({
      publishedAt: timestampFromMs(NOW - 600_000),
      status: StatusIncidentStatus.INVESTIGATING,
      public: true,
      components: [{ componentId: "checkout", overrideState: StatusComponentState.OUTAGE } as never],
    });
    mount(statusFake({ incidents: [overriding], maintenance: [running] }));
    const checkout = await screen.findByTestId("status-component-checkout");
    expect(within(checkout).getAllByRole("cell").map((cell) => cell.textContent)).toEqual(["CheckoutMeasured: Degraded", "Degraded", "OutageOverridden"]);
    expect(screen.queryByTestId("status-under-maintenance-checkout")).toBeNull();
  });

  it("lists past and cancelled windows on request", async () => {
    const user = userEvent.setup();
    const old = published({ id: "sm-old", title: "Last month's upgrade", startsAt: timestampFromMs(NOW - 30 * 24 * HOUR), endsAt: timestampFromMs(NOW - 30 * 24 * HOUR + HOUR) });
    const fake = statusFake({ incidents: [], maintenance: [old] });
    mount(fake);
    expect(await screen.findByTestId("status-no-maintenance")).toBeInTheDocument();
    await user.click(screen.getByTestId("status-include-past-maintenance"));
    expect(await screen.findByTestId("status-maintenance-sm-old")).toHaveTextContent("Completed");
    expect(fake.callsOf("ListStatusMaintenance").at(-1)!.req).toMatchObject({ environmentId: "env-prod", includePast: true });
  });
});

describe("a control plane without maintenance windows", () => {
  it("offers no maintenance, and incidents as before", async () => {
    const fake = statusFake({ maintenanceServed: false });
    mount(fake);
    expect(await screen.findByTestId("status-incident-si-1")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Open incident/ })).toBeEnabled();
    await waitFor(() => expect(fake.callsOf("ListStatusMaintenance").length).toBeGreaterThan(0));
    expect(screen.queryByRole("button", { name: /Schedule maintenance/ })).toBeNull();
    expect(screen.queryByTestId("status-maintenance-card")).toBeNull();
  });
});

describe("scheduling", () => {
  it("drafts a window and its first update from the declared components, then opens it", async () => {
    const user = userEvent.setup();
    const fake = statusFake({ incidents: [] });
    mount(fake);
    await user.click(await screen.findByRole("button", { name: /Schedule maintenance/ }));
    await user.type(screen.getByTestId("status-maintenance-title"), "Upgrading search");
    await user.click(within(screen.getByTestId("status-maintenance-components")).getByLabelText(/Storefront/));
    const start = Math.ceil(NOW / HOUR) * HOUR + 24 * HOUR;
    fireEvent.change(screen.getByTestId("status-maintenance-start"), { target: { value: toLocalInput(start) } });
    fireEvent.change(screen.getByTestId("status-maintenance-end"), { target: { value: toLocalInput(start + 2 * HOUR) } });
    await user.type(screen.getByTestId("status-maintenance-body"), "Search may be slow for a while.");
    await user.click(screen.getByTestId("status-maintenance-silence"));
    await user.click(screen.getByTestId("status-schedule-submit"));

    expect(await screen.findByTestId("status-maintenance-detail")).toHaveTextContent("Upgrading search");
    const req = fake.callsOf("ScheduleMaintenance")[0].req;
    expect(req).toMatchObject({ environmentId: "env-prod", title: "Upgrading search", componentIds: ["storefront"], body: "Search may be slow for a while.", silenceAlerts: false });
    expect(ms(req.startsAt as Timestamp)).toBe(fromLocalInput(toLocalInput(start)));
    expect(ms(req.endsAt as Timestamp)).toBe(fromLocalInput(toLocalInput(start + 2 * HOUR)));
    // Nothing public: the window and its first update are drafts.
    expect(screen.getByTestId("status-maintenance-detail")).toHaveTextContent("Not public");
    expect(screen.getByTestId("status-update-smu-new-1")).toHaveAttribute("data-phase", "draft");
    expect(screen.getByTestId("status-maintenance-silence-note")).toHaveTextContent("not silenced");
  });

  it("refuses times the server would refuse, before sending them", async () => {
    const user = userEvent.setup();
    const fake = statusFake({ incidents: [] });
    mount(fake);
    await user.click(await screen.findByRole("button", { name: /Schedule maintenance/ }));
    await user.type(screen.getByTestId("status-maintenance-title"), "Too long");
    await user.click(within(screen.getByTestId("status-maintenance-components")).getByLabelText(/Checkout/));
    await user.type(screen.getByTestId("status-maintenance-body"), "x");
    const start = NOW + 24 * HOUR;
    fireEvent.change(screen.getByTestId("status-maintenance-start"), { target: { value: toLocalInput(start) } });
    fireEvent.change(screen.getByTestId("status-maintenance-end"), { target: { value: toLocalInput(start + 8 * 24 * HOUR) } });
    expect(screen.getByTestId("status-maintenance-times-hint")).toHaveTextContent("at most 7 days long");
    expect(screen.getByTestId("status-schedule-submit")).toBeDisabled();
    fireEvent.change(screen.getByTestId("status-maintenance-end"), { target: { value: toLocalInput(start - HOUR) } });
    expect(screen.getByTestId("status-maintenance-times-hint")).toHaveTextContent("end after it starts");
    expect(fake.callsOf("ScheduleMaintenance")).toHaveLength(0);
  });
});

describe("one window", () => {
  it("publishes the first update with a preview of exactly what goes public, which publishes the window and makes its silence", async () => {
    const user = userEvent.setup();
    const fake = statusFake({ incidents: [], maintenance: [fakeMaintenance()] });
    mount(fake, <Harness initialMaintenance="sm-1" />);
    await user.click(within(await screen.findByTestId("status-update-sm-1-u1")).getByTestId("status-publish"));
    const preview = screen.getByTestId("status-public-preview");
    expect(preview).toHaveTextContent("Publishing makes this maintenance window public");
    expect(preview).toHaveTextContent("Upgrading the checkout database");
    expect(preview).toHaveTextContent("Checkout");
    expect(preview).toHaveTextContent("Scheduled");
    expect(within(preview).getByText("Checkout may pause for a few minutes.")).toBeInTheDocument();
    expect(preview).not.toHaveTextContent("tok-autopilot");
    expect(screen.getByTestId("status-publish-silence")).toHaveTextContent("silences the uptime alerts of Checkout");
    await user.click(screen.getByTestId("status-publish-submit"));
    expect(await screen.findByTestId("status-write-notice")).toHaveTextContent("Published");
    const req = fake.callsOf("PublishStatusUpdate")[0].req;
    expect(req).toMatchObject({ maintenanceId: "sm-1", expectedRevision: 1n, updateId: "sm-1-u1" });
    expect(req.incidentId).toBe("");
    await waitFor(() => expect(screen.getByTestId("status-maintenance-detail")).toHaveTextContent("On the public page"));
    expect(screen.getByTestId("status-maintenance-silence-note")).toHaveTextContent("silence sil-sm-1");
    expect(fake.maintenance("sm-1")!.updates[0].state).toBe(StatusUpdateState.PUBLISHED);
  });

  it("offers publishing only to a reader who may publish", async () => {
    mount(statusFake({ incidents: [], canPublish: false, maintenance: [fakeMaintenance()] }), <Harness initialMaintenance="sm-1" />);
    const draft = await screen.findByTestId("status-update-sm-1-u1");
    expect(within(draft).queryByTestId("status-publish")).toBeNull();
    expect(within(draft).getByTestId("status-edit-draft")).toBeEnabled();
    expect(screen.getByTestId("status-awaiting-publish")).toHaveTextContent("A draft is waiting for a person who may publish");
  });

  it("drafts an update at the window's step, naming the window", async () => {
    const user = userEvent.setup();
    const running = published({ startsAt: timestampFromMs(NOW - HOUR), endsAt: timestampFromMs(NOW + HOUR) });
    const fake = statusFake({ incidents: [], maintenance: [running] });
    mount(fake, <Harness initialMaintenance="sm-1" />);
    await user.click(await screen.findByTestId("status-draft-update"));
    expect(screen.getByRole("combobox", { name: "Status" })).toHaveValue(String(StatusMaintenanceStatus.IN_PROGRESS));
    await user.type(screen.getByTestId("status-update-body"), "Halfway there.");
    await user.click(screen.getByTestId("status-update-submit"));
    await waitFor(() => expect(fake.callsOf("DraftStatusUpdate")).toHaveLength(1));
    const req = fake.callsOf("DraftStatusUpdate")[0].req;
    expect(req).toMatchObject({ maintenanceId: "sm-1", expectedRevision: 1n, maintenanceStatus: StatusMaintenanceStatus.IN_PROGRESS, status: StatusIncidentStatus.UNSPECIFIED, body: "Halfway there." });
    expect(req.incidentId).toBe("");
    expect(await screen.findByTestId("status-write-notice")).toHaveTextContent("Draft saved");
  });

  it("edits a draft window with status:write alone, sending only what changed", async () => {
    const user = userEvent.setup();
    const fake = statusFake({ incidents: [], canPublish: false, maintenance: [fakeMaintenance()] });
    mount(fake, <Harness initialMaintenance="sm-1" />);
    await user.click(await screen.findByTestId("status-maintenance-edit"));
    const title = screen.getByTestId("status-maintenance-title");
    await user.clear(title);
    await user.type(title, "Upgrading the payments database");
    fireEvent.change(screen.getByTestId("status-maintenance-end"), { target: { value: toLocalInput(NOW + 4 * HOUR) } });
    await user.click(screen.getByTestId("status-edit-maintenance-submit"));
    expect(await screen.findByTestId("status-write-notice")).toHaveTextContent("Saved.");
    const req = fake.callsOf("UpdateMaintenance")[0].req;
    expect(req).toMatchObject({ maintenanceId: "sm-1", expectedRevision: 1n, title: "Upgrading the payments database", componentIds: [] });
    expect(ms(req.endsAt as Timestamp)).toBe(fromLocalInput(toLocalInput(NOW + 4 * HOUR)));
    expect(req.startsAt).toBeUndefined();
    expect(req.silenceAlerts).toBeUndefined();
    expect(screen.getByTestId("status-maintenance-detail")).toHaveTextContent("Upgrading the payments database");
  });

  it("leaves a published window's changes to a publisher, and says so", async () => {
    mount(statusFake({ incidents: [], canPublish: false, maintenance: [published()] }), <Harness initialMaintenance="sm-1" />);
    await screen.findByTestId("status-maintenance-detail");
    expect(screen.queryByTestId("status-maintenance-edit")).toBeNull();
    expect(screen.queryByTestId("status-maintenance-cancel")).toBeNull();
    expect(screen.getByTestId("status-maintenance-publisher-changes")).toHaveTextContent("a person who may publish (status:publish), signed in to the console in a browser, changes, ends or cancels it");
  });

  it("says a published window is changed only from a person's browser session, and keeps the edit", async () => {
    const user = userEvent.setup();
    const fake = statusFake({ incidents: [], consoleSession: false, maintenance: [published()] });
    mount(fake, <Harness initialMaintenance="sm-1" />);
    await user.click(await screen.findByTestId("status-maintenance-edit"));
    await user.click(within(screen.getByTestId("status-maintenance-components")).getByLabelText(/Storefront/));
    await user.click(screen.getByTestId("status-edit-maintenance-submit"));
    expect(await screen.findByTestId("status-write-error")).toHaveTextContent("Only a person signed in to the console in a browser can publish a maintenance window's updates, or change or cancel a window that is published");
    expect(fake.callsOf("UpdateMaintenance")[0].req).toMatchObject({ componentIds: ["checkout", "storefront"] });
    expect(within(screen.getByTestId("status-maintenance-components")).getByLabelText(/Storefront/)).toBeChecked();
    expect(fake.maintenance("sm-1")!.componentIds).toEqual(["checkout"]);
  });

  it("refetches on a revision conflict, keeps what the person wrote, and the retry names the new revision", async () => {
    const user = userEvent.setup();
    const fake = statusFake({ incidents: [], maintenance: [fakeMaintenance()] });
    mount(fake, <Harness initialMaintenance="sm-1" />);
    await user.click(await screen.findByTestId("status-maintenance-edit"));
    const title = screen.getByTestId("status-maintenance-title");
    await user.clear(title);
    await user.type(title, "Checkout database, take two");
    // Someone else changes the window while the dialog is open.
    fake.touchMaintenance("sm-1");
    const reads = fake.callsOf("GetStatusPage").length;
    await user.click(screen.getByTestId("status-edit-maintenance-submit"));
    expect(await screen.findByTestId("status-write-error")).toHaveTextContent("Someone else changed this maintenance window");
    expect(fake.callsOf("UpdateMaintenance")[0].req).toMatchObject({ expectedRevision: 1n });
    await waitFor(() => expect(fake.callsOf("GetStatusPage").length).toBeGreaterThan(reads));
    // The dialog kept the text; saving again carries the refetched revision.
    expect(screen.getByTestId("status-maintenance-title")).toHaveValue("Checkout database, take two");
    await user.click(screen.getByTestId("status-edit-maintenance-submit"));
    await waitFor(() => expect(fake.callsOf("UpdateMaintenance")).toHaveLength(2));
    expect(fake.callsOf("UpdateMaintenance")[1].req).toMatchObject({ expectedRevision: 2n, title: "Checkout database, take two" });
    expect(await screen.findByTestId("status-write-notice")).toHaveTextContent("Saved");
  });

  it("sends only what the person edited after a conflict: another writer's change to other fields stays", async () => {
    const user = userEvent.setup();
    const fake = statusFake({ incidents: [], maintenance: [fakeMaintenance()] });
    mount(fake, <Harness initialMaintenance="sm-1" />);
    await user.click(await screen.findByTestId("status-maintenance-edit"));
    const title = screen.getByTestId("status-maintenance-title");
    await user.clear(title);
    await user.type(title, "Checkout database, take two");
    // Another writer adds Storefront, extends the end and turns the silence off while the dialog is open.
    fake.changeMaintenance("sm-1", { componentIds: ["checkout", "storefront"], endsAt: NOW + 5 * HOUR, silenceAlerts: false });
    await user.click(screen.getByTestId("status-edit-maintenance-submit"));
    expect(await screen.findByTestId("status-write-error")).toHaveTextContent("Someone else changed this maintenance window");
    // The untouched fields now show the other writer's values; the person's title stays.
    await waitFor(() => expect(within(screen.getByTestId("status-maintenance-components")).getByLabelText(/Storefront/)).toBeChecked());
    expect(screen.getByTestId("status-maintenance-end")).toHaveValue(toLocalInput(NOW + 5 * HOUR));
    expect(screen.getByTestId("status-maintenance-silence")).not.toBeChecked();
    expect(screen.getByTestId("status-maintenance-title")).toHaveValue("Checkout database, take two");
    await user.click(screen.getByTestId("status-edit-maintenance-submit"));
    await waitFor(() => expect(fake.callsOf("UpdateMaintenance")).toHaveLength(2));
    const retry = fake.callsOf("UpdateMaintenance")[1].req;
    expect(retry).toMatchObject({ expectedRevision: 2n, title: "Checkout database, take two", componentIds: [] });
    expect(retry.endsAt).toBeUndefined();
    expect(retry.silenceAlerts).toBeUndefined();
    const stored = fake.maintenance("sm-1")!;
    expect(stored.componentIds).toEqual(["checkout", "storefront"]);
    expect(stored.silenceAlerts).toBe(false);
    expect(timestampMs(stored.endsAt!)).toBe(NOW + 5 * HOUR);
  });

  it("never shows a window in another environment: switching keeps the URL's window, and the page says it is not there", async () => {
    const user = userEvent.setup();
    const fake = statusFake({ incidents: [], maintenance: [fakeMaintenance()] });
    mount(fake, <Harness initialMaintenance="sm-1" />);
    expect(await screen.findByTestId("status-maintenance-detail")).toHaveTextContent("Upgrading the checkout database");
    await user.click(screen.getByRole("button", { name: "Switch to staging" }));
    expect(await screen.findByText("Couldn't find that maintenance window")).toBeInTheDocument();
    expect(screen.queryByTestId("status-maintenance-detail")).toBeNull();
    expect(screen.queryByTestId("status-maintenance-edit")).toBeNull();
    expect(fake.callsOf("ListStatusMaintenance").at(-1)!.req).toMatchObject({ environmentId: "env-staging", includePast: true });
  });

  it("cancels a window before it starts", async () => {
    const user = userEvent.setup();
    const fake = statusFake({ incidents: [], maintenance: [published()] });
    mount(fake, <Harness initialMaintenance="sm-1" />);
    await user.click(await screen.findByTestId("status-maintenance-cancel"));
    await user.click(screen.getByRole("button", { name: "Cancel maintenance" }));
    expect(await screen.findByTestId("status-write-notice")).toHaveTextContent("Cancelled. It leaves the status page");
    expect(fake.callsOf("CancelMaintenance")[0].req).toMatchObject({ maintenanceId: "sm-1", expectedRevision: 1n });
    expect(screen.getByTestId("status-maintenance-detail")).toHaveTextContent("Cancelled");
    expect(screen.queryByTestId("status-maintenance-edit")).toBeNull();
  });

  it("offers End now when the window started before the cancel arrived, and ends it", async () => {
    const user = userEvent.setup();
    const fake = statusFake({ incidents: [], maintenance: [published({ startsAt: timestampFromMs(NOW + 60_000), endsAt: timestampFromMs(NOW + 2 * HOUR) })] });
    mount(fake, <Harness initialMaintenance="sm-1" />);
    await user.click(await screen.findByTestId("status-maintenance-cancel"));
    // The window starts on the server while the person reads the confirmation.
    fake.advance(5 * 60_000);
    await user.click(screen.getByRole("button", { name: "Cancel maintenance" }));
    expect(await screen.findByTestId("status-write-error")).toHaveTextContent("already started, so it can't be cancelled. End it now instead.");
    await user.click(await screen.findByTestId("status-maintenance-end-offer"));
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "End now" }));
    await waitFor(() => expect(fake.callsOf("UpdateMaintenance")).toHaveLength(1));
    const req = fake.callsOf("UpdateMaintenance")[0].req;
    expect(req).toMatchObject({ maintenanceId: "sm-1", expectedRevision: 1n });
    expect(req.endsAt).toBeDefined();
    expect(req.startsAt).toBeUndefined();
    expect(await screen.findByTestId("status-write-notice")).toHaveTextContent("Ended.");
    await waitFor(() => expect(screen.getByTestId("status-maintenance-detail")).toHaveTextContent("Completed"));
  });

  it("says why the alert silence could not be made", async () => {
    mount(statusFake({ incidents: [], maintenance: [published({ silenceId: "", silenceError: "alert silencing is not configured here" })] }), <Harness initialMaintenance="sm-1" />);
    expect(await screen.findByTestId("status-maintenance-silence-note")).toHaveTextContent("Couldn't silence the uptime alerts: alert silencing is not configured here");
  });

  it("keeps every write control off in a read-only console, with its reason", async () => {
    renderWithTransport(
      <ObsReadOnlyProvider value={{ readOnly: true, reason: "Read-only demo" }}>
        <Harness initialMaintenance="sm-1" />
      </ObsReadOnlyProvider>,
      { transport: mockTransport(statusFake({ incidents: [], maintenance: [fakeMaintenance()] }).handlers) }
    );
    const draft = await screen.findByTestId("status-update-sm-1-u1");
    expect(within(draft).getByTestId("status-publish")).toBeDisabled();
    expect(screen.getByTestId("status-maintenance-edit")).toBeDisabled();
    expect(screen.getByTestId("status-maintenance-cancel")).toHaveAttribute("title", "Read-only demo");
  });
});
