// Copyright (c) 2026 Reliant Labs

/**
 * Who can see the status page, on the Uptime & Status page, against the
 * in-memory StatusService (statusFake.ts) on the wire. What is asserted is
 * what the page shows for each row of the state table (publication.ts) and
 * what it sends: Publish and Unpublish name the publication's revision, each
 * refusal is said in plain words (the page limit with its billing link), the
 * confirm dialogs say what becomes public and what stops working, focus opens
 * on the safe choice, the preview frame holds the rpc's bytes untouched, and
 * an older control plane (no publication, no rpcs) offers nothing that can
 * only fail. A private page never shows an address or a green globe.
 */

import { useState, type ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import { StatusIncidentStatus, StatusPageVisibility, StatusUpdateState } from "@/gen/controlplane/services/status/v1/status_pb";
import { mockTransport, renderWithTransport } from "@/lib/test-utils";

import { ObsReadOnlyProvider } from "../../obsReadOnly";
import { StatusPageView, type StatusPageHrefs } from "../StatusPageView";
import { PUBLICATION_FAST_POLL_MS, publicationPollInterval } from "@/hooks/status-queries";
import { fakeIncident, fakePublication, livePublication, NOW, PREVIEW_HTML, reasonError, statusFake } from "./statusFake";

vi.mock("@/components/forge-ui/link", () => ({
  default: ({ href, children, className, ...rest }: { href: string; children: ReactNode; className?: string }) => (
    <a href={href} className={className} {...rest}>
      {children}
    </a>
  ),
}));

// The active org whose roster names who published the page (useMemberEmails),
// and the viewer's role in it (who may set up billing).
const viewer = vi.hoisted(() => ({ role: "admin" }));
vi.mock("@/hooks/useOrgs", () => ({ useActiveOrg: () => ({ activeOrgId: "org-1", active: { id: "org-1", role: viewer.role } }) }));

// Set up billing is the app's own billing route (useGoToBilling navigates; no router here).
const billing = vi.hoisted(() => ({ calls: [] as unknown[][], go: () => {} }));
vi.mock("@/hooks/useGoToBilling", () => ({
  useGoToBilling: (...args: unknown[]) => {
    billing.calls.push(args);
    return billing.go;
  },
}));

const HREFS: StatusPageHrefs = {
  incident: (id) => `/forge/p/shop/observability/status-page?env=prod&incident=${id}`,
  maintenance: (id) => `/forge/p/shop/observability/status-page?env=prod&maintenance=${id}`,
  list: "/forge/p/shop/observability/status-page?env=prod",
  dashboards: "/forge/p/shop/observability/dashboards?env=prod",
  domains: "/forge/p/shop/domains?env=prod",
};

const MEMBERS = {
  "controlplane.v1.OrganizationService/ListMembers": () => ({ members: [{ userId: "user-ada", email: "ada@example.com", role: "admin" }], nextPageToken: "" }),
};

function Harness({ initialIncident }: { initialIncident?: string }) {
  const [incidentId, setIncidentId] = useState(initialIncident);
  return (
    <StatusPageView
      environmentId="env-prod"
      envName="prod"
      incidentId={incidentId}
      includeResolved={false}
      onIncludeResolved={() => {}}
      onOpened={(incident) => setIncidentId(incident.id)}
      onScheduled={() => {}}
      hrefs={HREFS}
    />
  );
}

function mount(fake: ReturnType<typeof statusFake>, ui: ReactNode = <Harness />, members = true) {
  return renderWithTransport(<>{ui}</>, { transport: mockTransport({ ...fake.handlers, ...(members ? MEMBERS : {}) }) });
}

const card = () => screen.findByTestId("status-visibility");

/**
 * Every load event a preview frame fires, recorded from the document's
 * capture phase (load does not bubble, but it is captured), so a test can
 * wait for a frame's own load instead of sleeping. Start it before the frame
 * mounts: a load that fired earlier can't be waited for.
 */
const frameLoadListeners = new Set<(event: Event) => void>();

function frameLoads() {
  const loaded: EventTarget[] = [];
  const record = (event: Event) => {
    if ((event.target as Element | null)?.getAttribute?.("data-testid") === "status-preview-frame") loaded.push(event.target!);
  };
  document.addEventListener("load", record, true);
  frameLoadListeners.add(record);
  return {
    /** Resolves once `frame` has fired its `n`th load, and React has handled it. */
    async seen(frame: Element, n = 1) {
      await waitFor(() => expect(loaded.filter((target) => target === frame)).toHaveLength(n));
      await act(async () => {});
    },
    stop: () => {
      document.removeEventListener("load", record, true);
      frameLoadListeners.delete(record);
    },
  };
}

const chip = () => screen.getByTestId("status-visibility-chip");

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  // A test that failed before its loads.stop() leaves no listener behind.
  for (const record of frameLoadListeners) document.removeEventListener("load", record, true);
  frameLoadListeners.clear();
});

/** A private page never shows an address, an Open page or a green globe. */
async function expectPrivateLook() {
  const section = await card();
  expect(section.className).toContain("border-dashed");
  expect(within(section).queryByTestId("status-visibility-address")).toBeNull();
  expect(within(section).queryByTestId("status-visibility-open")).toBeNull();
  expect(section.querySelector(".text-success-ink")).toBeNull();
}

describe("the visibility card, row by row", () => {
  it("an older control plane (no publication, no publish rpcs): Private, publishing isn't available yet, nothing to click", async () => {
    const fake = statusFake({ incidents: [] });
    mount(fake);
    const section = await card();
    expect(section).toHaveAttribute("data-state", "unavailable");
    expect(within(section).getByTestId("status-visibility-heading")).toHaveTextContent("Private");
    expect(within(section).getByTestId("status-visibility-unavailable")).toHaveTextContent("Publishing isn't available yet.");
    // Only that the page is private: no publication says nothing about whether it ever was public.
    expect(section).toHaveTextContent("Only people in your organization can see this page.");
    expect(section).not.toHaveTextContent(/never/i);
    expect(within(section).queryByTestId("status-visibility-preview")).toBeNull();
    expect(within(section).queryByTestId("status-visibility-publish")).toBeNull();
    expect(within(section).queryByRole("button", { name: "More actions" })).toBeNull();
    expect(chip()).toHaveTextContent("Private");
    await expectPrivateLook();
    expect(fake.callsOf("PreviewStatusPage")).toHaveLength(0);
  });

  it("private with publishing off: says so; Preview, no Publish", async () => {
    mount(statusFake({ incidents: [], publication: fakePublication({ publishingAvailable: false }) }));
    const section = await card();
    expect(within(section).getByTestId("status-visibility-unavailable")).toHaveTextContent("Publishing isn't available on this control plane yet");
    expect(within(section).getByTestId("status-visibility-preview")).toBeInTheDocument();
    expect(within(section).queryByTestId("status-visibility-publish")).toBeNull();
    await expectPrivateLook();
  });

  it("private, public before (revision past 0): says it isn't public now, never \"never\"", async () => {
    mount(statusFake({ incidents: [], publication: fakePublication({ revision: 6n }) }));
    const section = await card();
    expect(section).toHaveTextContent("Only people in your organization can see this page. It isn't public now.");
    expect(section).not.toHaveTextContent(/never/i);
  });

  it("private, never published: dashed, a lock, the word Private; Preview and Publish…", async () => {
    mount(statusFake({ incidents: [], publication: fakePublication() }));
    const section = await card();
    expect(section).toHaveAttribute("data-state", "private");
    expect(section).toHaveTextContent("Only people in your organization can see this page. It has never been made public.");
    expect(within(section).getByTestId("status-visibility-publish")).toBeEnabled();
    expect(chip()).toHaveTextContent("Private");
    await expectPrivateLook();
  });

  it("private, and the reader may not publish: no Publish button, says what is needed; Preview works", async () => {
    mount(statusFake({ incidents: [], canPublish: false, publication: fakePublication() }));
    const section = await card();
    expect(within(section).queryByTestId("status-visibility-publish")).toBeNull();
    expect(within(section).getByTestId("status-visibility-need-publish")).toHaveTextContent("To make it public you need the status:publish permission, signed in to the console in a browser.");
    expect(within(section).getByTestId("status-visibility-preview")).toBeEnabled();
  });

  it("being taken offline: never plain Private; it may still open, and Publish undoes it", async () => {
    mount(statusFake({ incidents: [], publication: livePublication({ visibility: StatusPageVisibility.PRIVATE, publishedAt: undefined, revision: 4n }) }));
    const section = await card();
    expect(section).toHaveAttribute("data-state", "going-offline");
    expect(within(section).getByTestId("status-visibility-heading")).toHaveTextContent("Being taken offline");
    expect(within(section).getByTestId("status-visibility-going-offline")).toHaveTextContent("It may still open for about a minute.");
    expect(within(section).getByTestId("status-visibility-going-offline-at")).toHaveTextContent("status.shop.example.com");
    expect(within(section).getByTestId("status-visibility-publish")).toBeEnabled();
    expect(chip()).not.toHaveTextContent("Private");
    expect(chip()).toHaveTextContent("Being taken offline");
  });

  it("being taken offline for more than about 3 minutes: says it is taking longer than usual", async () => {
    vi.useRealTimers();
    vi.useFakeTimers({ toFake: ["Date", "setInterval", "clearInterval"], shouldAdvanceTime: true });
    vi.setSystemTime(NOW);
    mount(statusFake({ incidents: [], publication: livePublication({ visibility: StatusPageVisibility.PRIVATE, revision: 4n }) }));
    await card();
    await act(async () => {
      vi.setSystemTime(NOW + 4 * 60_000);
      await vi.advanceTimersByTimeAsync(16_000);
    });
    expect(await screen.findByTestId("status-visibility-going-offline-slow")).toHaveTextContent("This is taking longer than usual, and the page may still be open.");
  });

  it("published, not written yet: Publishing, not live yet, even with a url; no address shown", async () => {
    mount(statusFake({ incidents: [], publication: livePublication({ lastWrittenAt: undefined }) }));
    const section = await card();
    expect(section).toHaveAttribute("data-state", "publishing");
    expect(within(section).getByTestId("status-visibility-heading")).toHaveTextContent("Publishing, not live yet");
    expect(chip()).toHaveTextContent("Publishing, not live yet");
    await expectPrivateLook();
  });

  it("public and live: solid edge, the green globe, the address to copy or open, Also at, and who published it by email", async () => {
    mount(statusFake({ incidents: [], publication: livePublication() }));
    const section = await card();
    expect(section).toHaveAttribute("data-state", "public");
    expect(section.className).not.toContain("border-dashed");
    expect(within(section).getByTestId("status-visibility-heading")).toHaveTextContent("Public");
    expect(section).toHaveTextContent("Anyone can open it");
    expect(within(section).getByTestId("status-visibility-address")).toHaveAttribute("href", "https://status.shop.example.com/");
    expect(within(section).getByTestId("status-visibility-open")).toHaveAttribute("href", "https://status.shop.example.com/");
    expect(within(section).getByTestId("status-visibility-also-at")).toHaveTextContent("Also at shop-status-7f3k2q.sites.reliantlabs.dev");
    expect(await within(section).findByText(/by ada@example\.com/)).toBeInTheDocument();
    expect(section).not.toHaveTextContent("user-ada");
    expect(chip()).toHaveTextContent("Public");
    expect(screen.getByTestId("status-components-caption")).toHaveTextContent("The public page shows the Shown state.");
  });

  it("public, by a member the roster does not have: the name is left out, never the id", async () => {
    mount(statusFake({ incidents: [], publication: livePublication() }), <Harness />, false);
    const facts = await screen.findByTestId("status-visibility-facts");
    expect(facts).toHaveTextContent("Made public");
    expect(facts).not.toHaveTextContent("user-ada");
    expect(facts).not.toHaveTextContent(" by ");
  });

  it("public, the last update failed: the server's sentence, and when visitors see Status unavailable", async () => {
    mount(statusFake({ incidents: [], publication: livePublication({ lastError: "writing the page to static hosting failed; it is retried automatically", lastWrittenAt: timestampFromMs(NOW - 5 * 60_000) }) }));
    const warning = await screen.findByTestId("status-visibility-warning");
    expect(warning).toHaveTextContent("The last update failed");
    // Only its first letter changes.
    expect(warning).toHaveTextContent("Writing the page to static hosting failed; it is retried automatically");
    expect(warning).toHaveTextContent("“Status unavailable”");
    // The server's sentence says it is retried: the card does not say it again.
    expect(warning).not.toHaveTextContent("Reliant keeps retrying");
    expect(chip()).toHaveTextContent("Public · Not updating");
  });

  it("public, over 12 minutes old with the server's sentence: says it is retried once, in the server's words", async () => {
    mount(statusFake({ incidents: [], publication: livePublication({ lastError: "the page could not be built; it is retried automatically", lastWrittenAt: timestampFromMs(NOW - 13 * 60_000) }) }));
    const warning = await screen.findByTestId("status-visibility-warning");
    expect(warning).toHaveTextContent("The page could not be built; it is retried automatically");
    expect(warning).not.toHaveTextContent("Reliant keeps retrying");
  });

  it("public, written over 12 minutes ago: says visitors see Status unavailable", async () => {
    mount(statusFake({ incidents: [], publication: livePublication({ lastWrittenAt: timestampFromMs(NOW - 13 * 60_000) }) }));
    expect(await screen.findByTestId("status-visibility-warning")).toHaveTextContent("Visitors see “Status unavailable”");
    // No sentence from the server: the card says it is retried.
    expect(screen.getByTestId("status-visibility-warning")).toHaveTextContent("Reliant keeps retrying.");
    expect(chip()).toHaveTextContent("Public · Status unavailable");
    expect(screen.getByTestId("status-components-caption")).toHaveTextContent("Once public");
  });

  it("public with publishing switched off: says the page isn't being updated", async () => {
    mount(statusFake({ incidents: [], publication: livePublication({ publishingAvailable: false }) }));
    expect(await screen.findByTestId("status-visibility-warning")).toHaveTextContent("The public page isn't being updated");
  });

  it("public, the release no longer declares it: what unpublishing would cost", async () => {
    mount(statusFake({ incidents: [], publication: livePublication({ declarationMissing: true }) }));
    const warning = await screen.findByTestId("status-visibility-warning");
    expect(warning).toHaveTextContent("prod’s current release no longer declares this page");
    expect(warning).toHaveTextContent("If you make it private now, you can't make it public again until a release does.");
    expect(chip()).toHaveTextContent("Public · Not declared");
  });

  it("an unknown visibility: neither Private nor Public is claimed", async () => {
    mount(statusFake({ incidents: [], publication: fakePublication({ visibility: StatusPageVisibility.UNSPECIFIED }) }));
    const section = await card();
    expect(within(section).getByTestId("status-visibility-unknown")).toHaveTextContent("treat it as if anyone can open it");
    expect(chip()).toHaveTextContent("Visibility unknown");
  });
});

describe("publishing", () => {
  it("confirms what becomes public and what never does, focuses Cancel, and sends the revision", async () => {
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    const fake = statusFake({ incidents: [], publication: fakePublication() });
    mount(fake);
    await user.click(within(await card()).getByTestId("status-visibility-publish"));
    const dialog = await screen.findByTestId("status-publish-page");
    expect(screen.getByText("Make this status page public?")).toBeInTheDocument();
    expect(screen.getByText("Anyone on the internet will be able to open it.")).toBeInTheDocument();
    expect(dialog).toHaveTextContent("each component’s name and description: Storefront and Checkout");
    expect(dialog).toHaveTextContent("daily uptime for up to 90 days");
    expect(dialog).toHaveTextContent("The incidents and maintenance you have already published, with their updates");
    expect(dialog).toHaveTextContent("Drafts, hidden updates, and who wrote or published anything");
    expect(dialog).toHaveTextContent("Your checks and the addresses they test");
    await waitFor(() => expect(screen.getByTestId("status-publish-cancel")).toHaveFocus());
    await user.click(screen.getByTestId("status-publish-page-submit"));
    await waitFor(() => expect(fake.callsOf("PublishStatusPage")).toHaveLength(1));
    expect(fake.callsOf("PublishStatusPage")[0].req).toMatchObject({ environmentId: "env-prod", expectedRevision: 0n });
    // Published, not written: not live yet.
    expect(await screen.findByTestId("status-visibility-publishing")).toBeInTheDocument();
  });

  it("the free page in use, as an org admin: Set up billing goes to the app's billing settings, whatever link the server sent", async () => {
    viewer.role = "admin";
    billing.calls = [];
    billing.go = vi.fn();
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    const fake = statusFake({ incidents: [], publication: fakePublication() });
    fake.refuse(
      "PublishStatusPage",
      new ConnectError("this organization already has its 1 free public status page; set it up from https://evil.example/pay", Code.FailedPrecondition, {
        "x-forge-error-reason": "status_page_limit",
        "x-forge-error-action-url": "https://evil.example/pay",
      })
    );
    mount(fake);
    await user.click(within(await card()).getByTestId("status-visibility-publish"));
    await user.click(await screen.findByTestId("status-publish-page-submit"));
    expect(await screen.findByText("This page is still private")).toBeInTheDocument();
    const refused = screen.getByTestId("status-publish-refused");
    expect(refused).toHaveTextContent("Not made public: your free public page is in use");
    // One billing sentence, not two.
    expect(refused.textContent?.match(/billing/gi)).toHaveLength(1);
    expect(screen.queryByTestId("status-publish-billing-ask")).toBeNull();
    expect(screen.queryByText(/evil\.example/)).toBeNull();
    const button = screen.getByTestId("status-publish-billing");
    expect(button).not.toHaveAttribute("href");
    await user.click(button);
    expect(billing.go).toHaveBeenCalledTimes(1);
    expect(billing.calls.at(-1)).toEqual(["status-page", expect.objectContaining({ tab: "hosting" })]);
  });

  it("the free page in use, as a member: no Set up billing, says who can", async () => {
    viewer.role = "member";
    try {
      const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
      const fake = statusFake({ incidents: [], publication: fakePublication() });
      fake.refuse("PublishStatusPage", new ConnectError("no", Code.FailedPrecondition, { "x-forge-error-reason": "status_page_limit" }));
      mount(fake);
      await user.click(within(await card()).getByTestId("status-visibility-publish"));
      await user.click(await screen.findByTestId("status-publish-page-submit"));
      expect(await screen.findByTestId("status-publish-refused")).toBeInTheDocument();
      expect(screen.queryByTestId("status-publish-billing")).toBeNull();
      expect(screen.getByTestId("status-publish-billing-ask")).toHaveTextContent("Only an organization owner or admin can set up billing.");
    } finally {
      viewer.role = "admin";
    }
  });

  it.each([
    ["console_session_required", Code.PermissionDenied, "Only a person signed in to the console in a browser can make a status page public"],
    ["status_publishing_unavailable", Code.FailedPrecondition, "Publishing isn't available on this control plane yet"],
    ["claimable_ineligible", Code.FailedPrecondition, "hasn't been claimed yet"],
    ["status_page_app_deletion_scheduled", Code.FailedPrecondition, "This app is scheduled for deletion, so its status page can't be public. Cancel the deletion first"],
  ])("refused with %s: says so in the dialog, and publishes nothing", async (reason, code, words) => {
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    const fake = statusFake({ incidents: [], publication: fakePublication() });
    fake.refuse("PublishStatusPage", reasonError(code, reason));
    mount(fake);
    await user.click(within(await card()).getByTestId("status-visibility-publish"));
    await user.click(await screen.findByTestId("status-publish-page-submit"));
    expect(await screen.findByTestId("status-publication-error")).toHaveTextContent(words);
    expect(fake.publication()!.visibility).toBe(StatusPageVisibility.PRIVATE);
  });

  it("a revision conflict re-reads the page and lets the person decide again; it never retries by itself", async () => {
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    const fake = statusFake({ incidents: [], publication: fakePublication() });
    mount(fake);
    await user.click(within(await card()).getByTestId("status-visibility-publish"));
    // Someone else publishes and unpublishes elsewhere: the revision moves on, still private.
    fake.changePublication({});
    const reads = fake.callsOf("GetStatusPage").length;
    await user.click(await screen.findByTestId("status-publish-page-submit"));
    expect(await screen.findByTestId("status-publication-error")).toHaveTextContent("Someone else made this page public or private");
    await waitFor(() => expect(fake.callsOf("GetStatusPage").length).toBeGreaterThan(reads));
    expect(fake.callsOf("PublishStatusPage")).toHaveLength(1);
    await user.click(screen.getByTestId("status-publish-page-submit"));
    await waitFor(() => expect(fake.callsOf("PublishStatusPage")).toHaveLength(2));
    // The re-read revision (1), never the stale one (0).
    expect(fake.callsOf("PublishStatusPage")[0].req).toMatchObject({ expectedRevision: 0n });
    expect(fake.callsOf("PublishStatusPage")[1].req).toMatchObject({ expectedRevision: 1n });
  });

  it("the read-only demo shows Publish disabled with its reason", async () => {
    renderWithTransport(
      <ObsReadOnlyProvider value={{ readOnly: true, reason: "Read-only demo" }}>
        <Harness />
      </ObsReadOnlyProvider>,
      { transport: mockTransport(statusFake({ incidents: [], publication: fakePublication() }).handlers) }
    );
    const publish = within(await card()).getByTestId("status-visibility-publish");
    expect(publish).toBeDisabled();
    expect(publish).toHaveAttribute("title", "Read-only demo");
  });
});

describe("unpublishing", () => {
  it("names the addresses that stop working within about a minute, focuses Keep it public, and sends the revision", async () => {
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    const fake = statusFake({ incidents: [], publication: livePublication() });
    mount(fake);
    await user.click(within(await card()).getByRole("button", { name: "More actions" }));
    await user.click(await screen.findByTestId("status-visibility-menu-unpublish"));
    const dialog = await screen.findByTestId("status-unpublish");
    expect(screen.getByText("Take this status page offline?")).toBeInTheDocument();
    expect(dialog).toHaveTextContent("Within about a minute, these addresses stop working for everyone:");
    expect(dialog).not.toHaveTextContent("within seconds");
    expect(dialog).toHaveTextContent("status.shop.example.com");
    expect(dialog).toHaveTextContent("shop-status-7f3k2q.sites.reliantlabs.dev");
    expect(dialog).toHaveTextContent("making it public again brings it back at the same place, with no new domain setup");
    await waitFor(() => expect(screen.getByTestId("status-unpublish-keep")).toHaveFocus());
    await user.click(screen.getByTestId("status-unpublish-submit"));
    await waitFor(() => expect(fake.callsOf("UnpublishStatusPage")).toHaveLength(1));
    expect(fake.callsOf("UnpublishStatusPage")[0].req).toMatchObject({ environmentId: "env-prod", expectedRevision: 3n });
    // Private, but its files are still there: being taken offline, never plain Private.
    expect(await screen.findByTestId("status-visibility-going-offline")).toBeInTheDocument();
  });

  it("is not offered to a reader who may not publish", async () => {
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    mount(statusFake({ incidents: [], canPublish: false, publication: livePublication() }));
    await user.click(within(await card()).getByRole("button", { name: "More actions" }));
    expect(screen.queryByTestId("status-visibility-menu-unpublish")).toBeNull();
    expect(screen.getByTestId("status-visibility-menu-history")).toBeInTheDocument();
  });

  it("says what unpublishing costs when the release no longer declares the page", async () => {
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    mount(statusFake({ incidents: [], publication: livePublication({ declarationMissing: true }) }));
    await user.click(within(await card()).getByRole("button", { name: "More actions" }));
    await user.click(await screen.findByTestId("status-visibility-menu-unpublish"));
    expect(await screen.findByTestId("status-unpublish-not-declared")).toHaveTextContent("you can’t publish it again until a release declares it");
  });
});

describe("the preview", () => {
  it("is PreviewStatusPage's index_html, byte for byte, in a sandboxed frame", async () => {
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    const fake = statusFake({ incidents: [], publication: fakePublication() });
    mount(fake);
    await user.click(within(await card()).getByTestId("status-visibility-preview"));
    const frame = await screen.findByTestId("status-preview-frame");
    expect(frame.getAttribute("srcdoc")).toBe(PREVIEW_HTML);
    expect(frame.getAttribute("sandbox")).toBe("");
    expect(screen.getByText("Exactly what visitors would see if the page were made public now. Nobody outside your organization can see it.")).toBeInTheDocument();
    expect(fake.callsOf("PreviewStatusPage")[0].req).toMatchObject({ environmentId: "env-prod" });
  });

  it("says links work on the public page only", async () => {
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    mount(statusFake({ incidents: [], publication: fakePublication() }));
    await user.click(within(await card()).getByTestId("status-visibility-preview"));
    expect(await screen.findByTestId("status-preview-links")).toHaveTextContent("Links work on the public page, not in this preview.");
  });

  it("a frame's first load never re-reads; a link clicked inside it (a second load) re-reads exactly once and starts the frame over", async () => {
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    const fake = statusFake({ incidents: [], publication: fakePublication() });
    mount(fake);
    const loads = frameLoads();
    await user.click(within(await card()).getByTestId("status-visibility-preview"));
    const first = await screen.findByTestId("status-preview-frame");
    // The frame's own first load (jsdom loads a srcdoc frame, as a browser does) re-reads nothing,
    // and keeps the frame: a re-read would ask again and mount a new one.
    await loads.seen(first);
    expect(fake.callsOf("PreviewStatusPage")).toHaveLength(1);
    expect(screen.getByTestId("status-preview-frame")).toBe(first);
    // The page's own Reload (or any link) navigates the frame: its second load.
    fireEvent.load(first);
    await waitFor(() => expect(fake.callsOf("PreviewStatusPage")).toHaveLength(2));
    const second = await screen.findByTestId("status-preview-frame");
    expect(second).not.toBe(first);
    expect(second.getAttribute("srcdoc")).toBe(PREVIEW_HTML);
    // The new frame's own first load is not a click: no loop.
    await loads.seen(second);
    expect(fake.callsOf("PreviewStatusPage")).toHaveLength(2);
    expect(screen.getByTestId("status-preview-frame")).toBe(second);
    loads.stop();
  });

  it("says so plainly when the re-read after a click inside the frame fails, never a blank frame", async () => {
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    const fake = statusFake({ incidents: [], publication: fakePublication() });
    mount(fake);
    const loads = frameLoads();
    await user.click(within(await card()).getByTestId("status-visibility-preview"));
    const frame = await screen.findByTestId("status-preview-frame");
    await loads.seen(frame);
    loads.stop();
    expect(fake.callsOf("PreviewStatusPage")).toHaveLength(1);
    expect(screen.getByTestId("status-preview-frame")).toBe(frame);
    fake.refuse("PreviewStatusPage", new ConnectError("storage returned 503 Service Unavailable", Code.Unavailable));
    fireEvent.load(frame);
    const error = await screen.findByTestId("status-preview-error");
    expect(error).toHaveTextContent("The preview couldn’t be built right now");
    expect(error).not.toHaveTextContent("503");
    expect(screen.queryByTestId("status-preview-frame")).toBeNull();
  });

  it("says so when the preview cannot be built, never a raw error", async () => {
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    const fake = statusFake({ incidents: [], publication: fakePublication() });
    fake.refuse("PreviewStatusPage", new ConnectError("storage returned 503 Service Unavailable", Code.Internal));
    mount(fake);
    await user.click(within(await card()).getByTestId("status-visibility-preview"));
    const error = await screen.findByTestId("status-preview-error");
    expect(error).toHaveTextContent("The preview couldn’t be built right now");
    expect(error).not.toHaveTextContent("503");
  });
});

describe("the page around the card", () => {
  it("puts the incidents first while one is open, then the card, then the components", async () => {
    mount(statusFake({ incidents: [fakeIncident()], publication: fakePublication() }));
    const section = await card();
    const incidents = await screen.findByTestId("status-incident-si-1");
    const components = screen.getByTestId("status-component-checkout");
    expect(incidents.compareDocumentPosition(section) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(section.compareDocumentPosition(components) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("leads with the card when no incident is open", async () => {
    mount(statusFake({ incidents: [], publication: fakePublication() }));
    const section = await card();
    const empty = await screen.findByTestId("status-no-incidents");
    const components = screen.getByTestId("status-component-checkout");
    // The card, then the components, then the (empty) incidents.
    expect(section.compareDocumentPosition(components) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(components.compareDocumentPosition(empty) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("keyboard order follows reading order: Preview, Publish…, then More actions", async () => {
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    mount(statusFake({ incidents: [], publication: fakePublication() }));
    const section = await card();
    within(section).getByTestId("status-visibility-preview").focus();
    await user.tab();
    expect(within(section).getByTestId("status-visibility-publish")).toHaveFocus();
    await user.tab();
    expect(within(section).getByRole("button", { name: "More actions" })).toHaveFocus();
  });

  it("on a private page, publishing an incident's update says nobody outside sees it, never within about a minute", async () => {
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    mount(statusFake({ publication: fakePublication() }), <Harness initialIncident="si-1" />);
    await user.click(within(await screen.findByTestId("status-update-su-1")).getByTestId("status-publish"));
    const preview = screen.getByTestId("status-public-preview");
    expect(preview).toHaveTextContent("The page is private, so only your organization sees it. If the page is made public later, everyone does.");
    expect(screen.getByTestId("status-publish-submit")).toHaveTextContent("Publish update");
    expect(preview).not.toHaveTextContent("within about a minute");
    expect(screen.getByRole("dialog").textContent).not.toMatch(/\b(it|the page|the status page) is published\b/i);
    await user.click(screen.getByTestId("status-publish-submit"));
    const notice = await screen.findByTestId("status-write-notice");
    expect(notice).toHaveTextContent("only your organization sees it");
    expect(notice).not.toHaveTextContent("within about a minute");
  });

  it.each([
    ["private", () => fakePublication(), true],
    ["public", () => livePublication(), false],
  ] as const)("on a %s page, opening, scheduling, drafting and resolving say who sees it", async (_, publication, privatePage) => {
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    const PRIVATE = "The status page is private: publishing the update shows it only to your organization. If the page is made public later, everyone sees it.";
    const check = (dialog: HTMLElement, publicSentence: string) => {
      if (privatePage) {
        expect(dialog).toHaveTextContent(PRIVATE);
        expect(dialog).not.toHaveTextContent("Nothing is public until");
      } else {
        expect(dialog).toHaveTextContent(publicSentence);
        expect(dialog).not.toHaveTextContent("only to your organization");
      }
      // "it is published" / "the page is published" could mean the page: an update is published, the page is made public.
      expect(dialog.textContent).not.toMatch(/\b(it|the page|the status page) is published\b/i);
    };
    mount(statusFake({ publication: publication() }), <Harness initialIncident="si-1" />);
    await user.click(await screen.findByRole("button", { name: "Open incident" }));
    check(await screen.findByRole("dialog"), "Nothing is public until a person publishes that update.");
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await user.click(screen.getByRole("button", { name: "Schedule maintenance" }));
    check(await screen.findByRole("dialog"), "Nothing is public until a person publishes that update.");
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await user.click(await screen.findByTestId("status-draft-update"));
    check(await screen.findByRole("dialog"), "Nothing is public until a person publishes it.");
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await user.click(screen.getByTestId("status-resolve"));
    check(await screen.findByRole("dialog"), "The incident resolves when a person publishes it.");
  });

  it("on a public page, publishing keeps saying within about a minute", async () => {
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    const published = fakeIncident({
      publishedAt: timestampFromMs(NOW - 600_000),
      status: StatusIncidentStatus.INVESTIGATING,
      public: true,
      updates: [
        { id: "su-1", incidentId: "si-1", status: StatusIncidentStatus.INVESTIGATING, body: "x", state: StatusUpdateState.PUBLISHED } as never,
        { id: "su-2", incidentId: "si-1", status: StatusIncidentStatus.IDENTIFIED, body: "y", state: StatusUpdateState.DRAFT } as never,
      ],
    });
    mount(statusFake({ incidents: [published], publication: livePublication() }), <Harness initialIncident="si-1" />);
    await user.click(within(await screen.findByTestId("status-update-su-2")).getByTestId("status-publish"));
    expect(screen.getByTestId("status-public-preview")).toHaveTextContent("within about a minute");
  });

  it("the header subtitle never says what your users see", async () => {
    mount(statusFake({ incidents: [], publication: fakePublication() }));
    await card();
    expect(screen.queryByText(/What your users see/)).toBeNull();
    expect(screen.getByTestId("status-components-caption")).toHaveTextContent("Once public, the page shows the Shown state.");
  });
});

describe("re-reading while the state moves", () => {
  it("polls fast while published-not-live or going offline, slowly while public, never while private", () => {
    const page = (publication: ReturnType<typeof fakePublication> | undefined) => ({ publication }) as never;
    expect(publicationPollInterval(page(livePublication({ lastWrittenAt: undefined })), NOW)).toBe(PUBLICATION_FAST_POLL_MS);
    expect(publicationPollInterval(page(livePublication({ visibility: StatusPageVisibility.PRIVATE })), NOW)).toBe(PUBLICATION_FAST_POLL_MS);
    expect(publicationPollInterval(page(livePublication()), NOW)).toBe(60_000);
    expect(publicationPollInterval(page(fakePublication()), NOW)).toBe(false);
    expect(publicationPollInterval(page(undefined), NOW)).toBe(false);
  });
});
