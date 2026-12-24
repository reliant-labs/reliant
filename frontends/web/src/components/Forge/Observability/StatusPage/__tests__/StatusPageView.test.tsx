// Copyright (c) 2026 Reliant Labs

/**
 * Observability › Uptime & Status page against an in-memory StatusService
 * (statusFake.ts) on the wire: the generated hooks, the page's requests and
 * the server's refusals run as in production. What is asserted is what the
 * page sends (each write names the incident's revision) and what it shows:
 * the opt-in empty state, the components and their overrides, the incidents,
 * the draft → publish flow by can_publish (with its public preview), a
 * revision conflict, and the console-session refusal.
 */

import { useState, type ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import { StatusComponentState, StatusIncidentStatus, StatusUpdateState } from "@/gen/controlplane/services/status/v1/status_pb";
import { mockTransport, renderWithTransport } from "@/lib/test-utils";

import { ObsReadOnlyProvider } from "../../obsReadOnly";
import { StatusPageView, type StatusPageHrefs } from "../StatusPageView";
import { fakeIncident, NOW, reasonError, statusFake } from "./statusFake";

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

function Harness({ initialIncident, onOpened = () => {} }: { initialIncident?: string; onOpened?: (id: string) => void }) {
  const [incidentId, setIncidentId] = useState(initialIncident);
  const [resolved, setResolved] = useState(false);
  return (
    <StatusPageView
      environmentId="env-prod"
      envName="prod"
      incidentId={incidentId}
      includeResolved={resolved}
      onIncludeResolved={setResolved}
      onOpened={(incident) => {
        onOpened(incident.id);
        setIncidentId(incident.id);
      }}
      onScheduled={() => {}}
      hrefs={HREFS}
    />
  );
}

function mount(fake: ReturnType<typeof statusFake>, ui: ReactNode = <Harness />) {
  return renderWithTransport(<>{ui}</>, { transport: mockTransport(fake.handlers) });
}

afterEach(() => cleanup());

describe("an environment without a status page", () => {
  it("explains the page is opt-in and shows the forge.StatusPage declaration to add", async () => {
    mount(statusFake({ declared: false }));
    const empty = await screen.findByTestId("status-not-declared");
    expect(empty).toHaveTextContent("prod has no status page");
    expect(empty).toHaveTextContent("deploy/kcl/prod/main.k");
    expect(screen.getByTestId("status-snippet").textContent).toContain("status_page = forge.StatusPage {");
    expect(screen.getByTestId("status-snippet").textContent).toContain('forge.StatusComponent {name = "Website", checks = ["web"]}');
    expect(within(empty).getByRole("link", { name: "Dashboards" })).toHaveAttribute("href", HREFS.dashboards);
    expect(screen.queryByRole("button", { name: /Open incident/ })).toBeNull();
  });

  it("says so when the control plane does not run status pages yet", async () => {
    const fake = statusFake();
    fake.refuse("GetStatusPage", new ConnectError("unimplemented", Code.Unimplemented));
    mount(fake);
    expect(await screen.findByText("Status pages aren't available here yet")).toBeInTheDocument();
  });
});

describe("the page", () => {
  it("lists the declared components with their shown state, labelling an override with its incident", async () => {
    const published = fakeIncident({
      publishedAt: timestampFromMs(NOW - 600_000),
      status: StatusIncidentStatus.INVESTIGATING,
      public: true,
      components: [{ componentId: "checkout", overrideState: StatusComponentState.OUTAGE } as never],
    });
    mount(statusFake({ incidents: [published] }));
    const checkout = await screen.findByTestId("status-component-checkout");
    // The first cell also holds the phone's stacked Measured line (sm:hidden); the Measured column is hidden below sm.
    expect(within(checkout).getAllByRole("cell").map((cell) => cell.textContent)).toEqual(["CheckoutMeasured: Degraded", "Degraded", "OutageOverridden"]);
    expect(within(checkout).getByTestId("status-component-measured-stacked")).toHaveClass("sm:hidden", "flex-wrap");
    expect(within(checkout).getAllByRole("cell")[1]).toHaveClass("hidden", "sm:table-cell");
    expect(screen.getByRole("columnheader", { name: "Measured" })).toHaveClass("hidden", "sm:table-cell");
    expect(screen.getByTestId("status-overridden-checkout")).toHaveAttribute("href", HREFS.incident("si-1"));
    expect(within(screen.getByTestId("status-component-storefront")).queryByText("Overridden")).toBeNull();
  });

  it("lists open incidents, drafts included, and resolved ones on request", async () => {
    const user = userEvent.setup();
    const resolved = fakeIncident({ id: "si-old", title: "Emails were late", status: StatusIncidentStatus.RESOLVED, publishedAt: timestampFromMs(NOW - 86_400_000), resolvedAt: timestampFromMs(NOW - 80_000_000), updates: [] });
    const fake = statusFake({ incidents: [fakeIncident(), resolved] });
    mount(fake);
    const row = await screen.findByTestId("status-incident-si-1");
    expect(row).toHaveTextContent("Checkout is failing");
    expect(row).toHaveTextContent("Draft");
    expect(row).toHaveTextContent("1 draft to publish");
    // On a phone the Impact and Started columns are hidden and stack under the name instead.
    expect(within(row).getByTestId("status-incident-stacked")).toHaveClass("sm:hidden");
    expect(within(row).getByTestId("status-incident-stacked").textContent).toMatch(/^(Unknown impact|Minor|Major|Critical) · \S/);
    expect(screen.getByRole("columnheader", { name: "Impact" })).toHaveClass("hidden", "sm:table-cell");
    expect(screen.getByRole("columnheader", { name: "Started" })).toHaveClass("hidden", "sm:table-cell");
    expect(screen.queryByTestId("status-incident-si-old")).toBeNull();
    await user.click(screen.getByTestId("status-include-resolved"));
    expect(await screen.findByTestId("status-incident-si-old")).toHaveTextContent("Resolved");
    expect(fake.callsOf("ListStatusIncidents").at(-1)!.req).toMatchObject({ environmentId: "env-prod", includeResolved: true });
  });

  it("opens an incident as a draft from the declared components", async () => {
    const user = userEvent.setup();
    const opened = vi.fn();
    const fake = statusFake({ incidents: [] });
    mount(fake, <Harness onOpened={opened} />);
    expect(await screen.findByTestId("status-no-incidents")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /Open incident/ }));
    await user.type(screen.getByTestId("status-open-title"), "Search is slow");
    await user.click(within(screen.getByTestId("status-open-components")).getByLabelText(/Storefront/));
    await user.type(screen.getByTestId("status-open-body"), "Searching takes longer than usual.");
    await user.click(screen.getByTestId("status-open-submit"));
    await waitFor(() => expect(opened).toHaveBeenCalledWith("si-new-1"));
    expect(fake.callsOf("CreateStatusIncident")[0].req).toMatchObject({
      environmentId: "env-prod",
      title: "Search is slow",
      componentIds: ["storefront"],
      status: StatusIncidentStatus.INVESTIGATING,
      body: "Searching takes longer than usual.",
    });
    expect(await screen.findByTestId("status-incident-detail")).toHaveTextContent("Search is slow");
  });
});

describe("one incident", () => {
  it("shows every update's state and author, and offers Publish only to a reader who may publish", async () => {
    mount(statusFake({ canPublish: false }), <Harness initialIncident="si-1" />);
    const draft = await screen.findByTestId("status-update-su-1");
    expect(draft).toHaveAttribute("data-phase", "draft");
    expect(within(draft).getByTestId("status-update-author")).toHaveTextContent("Agent · tok-autopilot");
    expect(within(draft).queryByTestId("status-publish")).toBeNull();
    expect(within(draft).getByTestId("status-edit-draft")).toBeEnabled();
    expect(screen.getByTestId("status-awaiting-publish")).toHaveTextContent("A draft is waiting for a person who may publish");
    // No override control either: overriding is a publisher's.
    expect(screen.queryByRole("combobox", { name: /Override/ })).toBeNull();
  });

  it("offers nothing to change to a reader who may only read", async () => {
    mount(statusFake({ canDraft: false, canPublish: false }), <Harness initialIncident="si-1" />);
    await screen.findByTestId("status-update-su-1");
    expect(screen.queryByTestId("status-edit-draft")).toBeNull();
    expect(screen.queryByTestId("status-draft-update")).toBeNull();
    expect(screen.queryByRole("button", { name: /Open incident/ })).toBeNull();
    expect(screen.getByTestId("status-access-note")).toHaveTextContent("You can read this page");
  });

  it("publishes the previewed text, after a preview of exactly what goes public, with the incident's revision", async () => {
    const user = userEvent.setup();
    const fake = statusFake();
    mount(fake, <Harness initialIncident="si-1" />);
    await user.click(within(await screen.findByTestId("status-update-su-1")).getByTestId("status-publish"));
    const preview = screen.getByTestId("status-public-preview");
    expect(preview).toHaveTextContent("Publishing makes this incident public");
    expect(preview).toHaveTextContent("within about a minute");
    expect(preview).toHaveTextContent("Checkout is failing");
    expect(preview).toHaveTextContent("Major impact · Checkout");
    expect(preview).toHaveTextContent("Investigating");
    expect(within(preview).getByText("Some payments fail.")).toBeInTheDocument();
    expect(within(preview).getByText("You are not charged.")).toBeInTheDocument();
    // Never public: who wrote it, or that an agent did.
    expect(preview).not.toHaveTextContent("tok-autopilot");
    expect(preview).not.toHaveTextContent("Agent");
    await user.click(screen.getByTestId("status-publish-submit"));
    expect(await screen.findByTestId("status-write-notice")).toHaveTextContent("Published");
    // The previewed text, always: never "whatever the draft says by then".
    expect(fake.callsOf("PublishStatusUpdate")[0].req).toMatchObject({ incidentId: "si-1", expectedRevision: 1n, updateId: "su-1", body: "Some payments fail.\n\nYou are not charged." });
    await waitFor(() => expect(screen.getByTestId("status-update-su-1")).toHaveAttribute("data-phase", "published"));
    expect(fake.incident("si-1")!.updates[0].state).toBe(StatusUpdateState.PUBLISHED);
  });

  it("publishes the person's edit when the text was changed, and the preview follows it", async () => {
    const user = userEvent.setup();
    const fake = statusFake();
    mount(fake, <Harness initialIncident="si-1" />);
    await user.click(within(await screen.findByTestId("status-update-su-1")).getByTestId("status-publish"));
    const body = screen.getByTestId("status-publish-body");
    await user.clear(body);
    await user.type(body, "Payments are failing for some people.");
    expect(screen.getByTestId("status-public-preview")).toHaveTextContent("Payments are failing for some people.");
    await user.click(screen.getByTestId("status-publish-submit"));
    await waitFor(() => expect(fake.callsOf("PublishStatusUpdate")).toHaveLength(1));
    expect(fake.callsOf("PublishStatusUpdate")[0].req).toMatchObject({ body: "Payments are failing for some people." });
  });

  it("refetches on a revision conflict, says so, and the retry names the new revision", async () => {
    const user = userEvent.setup();
    const fake = statusFake();
    mount(fake, <Harness initialIncident="si-1" />);
    await screen.findByTestId("status-update-su-1");
    // Someone else changes the incident after the page read it.
    fake.touch("si-1");
    const reads = fake.callsOf("GetStatusPage").length;
    await user.click(screen.getByTestId("status-draft-update"));
    await user.type(screen.getByTestId("status-update-body"), "We found it.");
    await user.click(screen.getByTestId("status-update-submit"));
    expect(await screen.findByTestId("status-write-error")).toHaveTextContent("Someone else changed this incident");
    expect(fake.callsOf("DraftStatusUpdate")[0].req).toMatchObject({ expectedRevision: 1n });
    await waitFor(() => expect(fake.callsOf("GetStatusPage").length).toBeGreaterThan(reads));
    // The dialog kept the text; submitting again carries the refetched revision.
    expect(screen.getByTestId("status-update-body")).toHaveValue("We found it.");
    await user.click(screen.getByTestId("status-update-submit"));
    await waitFor(() => expect(fake.callsOf("DraftStatusUpdate")).toHaveLength(2));
    expect(fake.callsOf("DraftStatusUpdate")[1].req).toMatchObject({ expectedRevision: 2n, body: "We found it." });
    expect(await screen.findByTestId("status-write-notice")).toHaveTextContent("Draft saved");
  });

  it("never publishes a draft someone else changed since the preview: it shows the new one and asks again", async () => {
    const user = userEvent.setup();
    const fake = statusFake();
    mount(fake, <Harness initialIncident="si-1" />);
    await user.click(within(await screen.findByTestId("status-update-su-1")).getByTestId("status-publish"));
    expect(screen.getByTestId("status-public-preview")).toHaveTextContent("Investigating");
    // Another author rewrites the draft, and resolves it, while the dialog is open.
    fake.editDraft("si-1", "su-1", { body: "All fixed.", status: StatusIncidentStatus.RESOLVED });
    await user.click(screen.getByTestId("status-publish-submit"));
    expect(await screen.findByTestId("status-write-error")).toHaveTextContent("Someone else changed this incident");
    // Refetched: the dialog shows the draft as it now is, says so, and published nothing.
    expect(await screen.findByTestId("status-publish-changed")).toBeInTheDocument();
    expect(screen.getByTestId("status-publish-body")).toHaveValue("All fixed.");
    expect(screen.getByTestId("status-public-preview")).toHaveTextContent("Resolved");
    expect(screen.getByTestId("status-public-preview")).toHaveTextContent("All fixed.");
    expect(fake.incident("si-1")!.updates[0].state).toBe(StatusUpdateState.DRAFT);
    // Publishing now sends exactly what is previewed, at the new revision.
    await user.click(screen.getByTestId("status-publish-submit"));
    await waitFor(() => expect(fake.callsOf("PublishStatusUpdate")).toHaveLength(2));
    expect(fake.callsOf("PublishStatusUpdate")[1].req).toMatchObject({ expectedRevision: 2n, body: "All fixed." });
  });

  it("keeps the person's own edit when someone else changes the draft, and still asks again", async () => {
    const user = userEvent.setup();
    const fake = statusFake();
    mount(fake, <Harness initialIncident="si-1" />);
    await user.click(within(await screen.findByTestId("status-update-su-1")).getByTestId("status-publish"));
    await user.clear(screen.getByTestId("status-publish-body"));
    await user.type(screen.getByTestId("status-publish-body"), "My words.");
    fake.editDraft("si-1", "su-1", { body: "Their words.", status: StatusIncidentStatus.IDENTIFIED });
    await user.click(screen.getByTestId("status-publish-submit"));
    expect(await screen.findByTestId("status-publish-changed")).toBeInTheDocument();
    expect(screen.getByTestId("status-publish-body")).toHaveValue("My words.");
    expect(screen.getByTestId("status-public-preview")).toHaveTextContent("Identified");
    expect(fake.callsOf("PublishStatusUpdate")).toHaveLength(1);
  });

  it("says so, and offers no publish, when the draft was published or discarded meanwhile", async () => {
    const user = userEvent.setup();
    const fake = statusFake();
    mount(fake, <Harness initialIncident="si-1" />);
    await user.click(within(await screen.findByTestId("status-update-su-1")).getByTestId("status-publish"));
    fake.incident("si-1")!.updates[0].state = StatusUpdateState.DISCARDED;
    fake.touch("si-1");
    await user.click(screen.getByTestId("status-publish-submit"));
    expect(await screen.findByTestId("status-publish-gone")).toBeInTheDocument();
    expect(screen.getByTestId("status-publish-submit")).toBeDisabled();
  });

  it("opens a link to an incident past the first page of history", async () => {
    const old = Array.from({ length: 5 }, (_, i) =>
      fakeIncident({ id: `si-old-${i}`, title: `Old incident ${i}`, status: StatusIncidentStatus.RESOLVED, publishedAt: timestampFromMs(NOW - (i + 2) * 86_400_000), updates: [] })
    );
    const fake = statusFake({ incidents: [fakeIncident(), ...old], pageSize: 2 });
    mount(fake, <Harness initialIncident="si-old-4" />);
    expect(await screen.findByTestId("status-incident-detail")).toHaveTextContent("Old incident 4");
    expect(fake.callsOf("ListStatusIncidents").map((call) => call.req.pageToken)).toEqual(["", "2", "4"]);
  });

  it("stops reading the history when a page fails, and reads on only when the person retries", async () => {
    const user = userEvent.setup();
    const old = Array.from({ length: 5 }, (_, i) =>
      fakeIncident({ id: `si-old-${i}`, title: `Old incident ${i}`, status: StatusIncidentStatus.RESOLVED, publishedAt: timestampFromMs(NOW - (i + 2) * 86_400_000), updates: [] })
    );
    const fake = statusFake({ incidents: [fakeIncident(), ...old], pageSize: 2 });
    fake.refusePage("2", reasonError(Code.PermissionDenied, "scope_missing", "you may not read this environment's incidents"));
    mount(fake, <Harness initialIncident="si-old-4" />);
    expect(await screen.findByText("Couldn't load the incident")).toBeInTheDocument();
    const pages = () => fake.callsOf("ListStatusIncidents").map((call) => call.req.pageToken);
    expect(pages()).toEqual(["", "2"]);
    // Several renders and effect runs later, still no automatic request.
    await new Promise((resolve) => setTimeout(resolve, 200));
    expect(screen.getByText("Couldn't load the incident")).toBeInTheDocument();
    expect(pages()).toEqual(["", "2"]);

    fake.allowPage("2");
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByTestId("status-incident-detail")).toHaveTextContent("Old incident 4");
    expect(pages()).toEqual(["", "2", "2", "4"]);
  });

  it("says an incident is not there only once the whole history was read", async () => {
    const old = Array.from({ length: 3 }, (_, i) => fakeIncident({ id: `si-old-${i}`, status: StatusIncidentStatus.RESOLVED, updates: [] }));
    const fake = statusFake({ incidents: [fakeIncident(), ...old], pageSize: 2 });
    mount(fake, <Harness initialIncident="si-nope" />);
    expect(await screen.findByText("Couldn't find that incident")).toBeInTheDocument();
    expect(fake.callsOf("ListStatusIncidents")).toHaveLength(2);
  });

  it("says a publish must come from a person in the console when the session is not one", async () => {
    const user = userEvent.setup();
    const fake = statusFake();
    fake.refuse("PublishStatusUpdate", reasonError(Code.PermissionDenied, "console_session_required"));
    mount(fake, <Harness initialIncident="si-1" />);
    await user.click(within(await screen.findByTestId("status-update-su-1")).getByTestId("status-publish"));
    await user.click(screen.getByTestId("status-publish-submit"));
    expect(await screen.findByTestId("status-write-error")).toHaveTextContent("Only a person signed in to the console in a browser can publish");
  });

  it("resolves by drafting a RESOLVED update", async () => {
    const user = userEvent.setup();
    const fake = statusFake();
    mount(fake, <Harness initialIncident="si-1" />);
    await user.click(await screen.findByTestId("status-resolve"));
    await user.type(screen.getByTestId("status-update-body"), "All good now.");
    await user.click(screen.getByTestId("status-update-submit"));
    await waitFor(() => expect(fake.callsOf("DraftStatusUpdate")).toHaveLength(1));
    expect(fake.callsOf("DraftStatusUpdate")[0].req).toMatchObject({ status: StatusIncidentStatus.RESOLVED, updateId: "", body: "All good now." });
  });

  it("overrides a component and hides a published update with a reason, keeping it in the ledger", async () => {
    const user = userEvent.setup();
    const published = fakeIncident({
      publishedAt: timestampFromMs(NOW - 600_000),
      status: StatusIncidentStatus.INVESTIGATING,
      public: true,
      updates: [{ id: "su-1", incidentId: "si-1", status: StatusIncidentStatus.INVESTIGATING, body: "It broke at db-7.internal", state: StatusUpdateState.PUBLISHED, authorKind: "person", authorEmail: "maya@example.com" } as never],
    });
    const fake = statusFake({ incidents: [published] });
    mount(fake, <Harness initialIncident="si-1" />);
    await user.selectOptions(await screen.findByRole("combobox", { name: "Override Checkout" }), String(StatusComponentState.OUTAGE));
    await waitFor(() => expect(fake.callsOf("SetComponentOverride")).toHaveLength(1));
    expect(fake.callsOf("SetComponentOverride")[0].req).toMatchObject({ incidentId: "si-1", expectedRevision: 1n, componentId: "checkout", state: StatusComponentState.OUTAGE });
    expect(await screen.findByTestId("status-write-notice")).toHaveTextContent("Override set");

    await user.click(within(screen.getByTestId("status-update-su-1")).getByTestId("status-hide"));
    await user.type(screen.getByTestId("status-hide-reason"), "Named an internal host");
    await user.click(screen.getByTestId("status-hide-submit"));
    await waitFor(() => expect(screen.getByTestId("status-update-su-1")).toHaveAttribute("data-phase", "hidden"));
    expect(fake.callsOf("HideStatusUpdate")[0].req).toMatchObject({ expectedRevision: 2n, reason: "Named an internal host" });
    expect(screen.getByTestId("status-update-hidden-reason")).toHaveTextContent("Named an internal host");
    // Still in the ledger, still readable here.
    expect(screen.getByTestId("status-update-su-1")).toHaveTextContent("It broke at db-7.internal");
  });

  it("discards a draft, which stays in the history marked discarded", async () => {
    const user = userEvent.setup();
    const fake = statusFake();
    mount(fake, <Harness initialIncident="si-1" />);
    await user.click(within(await screen.findByTestId("status-update-su-1")).getByTestId("status-discard"));
    await user.click(screen.getByRole("button", { name: "Discard draft" }));
    await waitFor(() => expect(screen.getByTestId("status-update-su-1")).toHaveAttribute("data-phase", "discarded"));
    expect(fake.callsOf("DiscardStatusDraft")[0].req).toMatchObject({ incidentId: "si-1", expectedRevision: 1n, updateId: "su-1" });
  });

  it("keeps every write control off in a read-only console, with its reason", async () => {
    renderWithTransport(
      <ObsReadOnlyProvider value={{ readOnly: true, reason: "Read-only demo" }}>
        <Harness initialIncident="si-1" />
      </ObsReadOnlyProvider>,
      { transport: mockTransport(statusFake().handlers) }
    );
    const draft = await screen.findByTestId("status-update-su-1");
    expect(within(draft).getByTestId("status-publish")).toBeDisabled();
    expect(within(draft).getByTestId("status-publish")).toHaveAttribute("title", "Read-only demo");
    expect(screen.getByTestId("status-draft-update")).toBeDisabled();
    expect(screen.getByRole("combobox", { name: "Override Checkout" })).toBeDisabled();
  });
});
