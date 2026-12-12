// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Signals over GtmService (a mock transport): the inbox lists signals
 * with their draft (talking points for Hacker News), Mark replied needs the
 * reply's https URL, Dismiss sends its reason, third-party text renders as
 * text, a monitor turns on through UpsertSignalMonitor, and the Overview
 * counts the signals to review.
 */

import { create } from "@bufbuild/protobuf";
import {
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GtmActorKind } from "@/gen/reliant/v1/gtm_common_pb";
import {
  GtmSignalDraftKind,
  GtmSignalMonitorSchema,
  GtmSignalMonitorStatus,
  GtmSignalQueryListSchema,
  GtmSignalSchema,
  GtmSignalSource,
  GtmSignalStatus,
} from "@/gen/reliant/v1/gtm_signals_pb";

import { OverviewView } from "../../Overview/OverviewPage";
import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { SignalsView } from "../SignalsPage";
import { TALKING_POINTS_LABEL } from "../signals";

const toasts = vi.hoisted(() => ({
  success: vi.fn(),
  warning: vi.fn(),
  error: vi.fn(),
  info: vi.fn(),
}));
vi.mock("@/lib/toast-manager", () => ({ toast: toasts }));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

const hnSignal = create(GtmSignalSchema, {
  id: "sig-hn",
  source: GtmSignalSource.HN,
  url: "https://news.ycombinator.com/item?id=1",
  whereLabel: "Ask HN",
  title: "Coffee for a remote team?",
  score: 0.86,
  why: "Asks for a per-person subscription.",
  draftMd: "- Ship to each person\n- Say you run a roastery",
  draftKind: GtmSignalDraftKind.TALKING_POINTS,
  status: GtmSignalStatus.NEW,
  revision: 2,
});
const lobsters = create(GtmSignalSchema, {
  id: "sig-xss",
  source: GtmSignalSource.LOBSTERS,
  url: "https://lobste.rs/s/x",
  title: "<script>alert(1)</script>",
  score: 0.7,
  draftMd: "Same problem here.",
  draftKind: GtmSignalDraftKind.REPLY,
  status: GtmSignalStatus.NEW,
  revision: 1,
});

const reads = (
  update = vi.fn((req: unknown) => ({
    signal: { ...hnSignal, ...(req as object) },
  })),
) => ({
  "GtmService.ListSignals": {
    response: { signals: [hnSignal, lobsters], newCount: 2n },
  },
  "GtmService.UpdateSignal": update,
});

describe("the inbox", () => {
  it.each([
    ["New", GtmSignalStatus.NEW],
    ["Replied", GtmSignalStatus.REPLIED],
    ["Dismissed", GtmSignalStatus.DISMISSED],
  ])("paginates %s signals and resets pagination when filters change", async (_, status) => {
    const list = vi.fn((req: unknown) => {
      const { pageToken } = req as { pageToken?: string };
      return {
        signals: pageToken
          ? [{ ...hnSignal, id: "later", title: "Beyond the first hundred", status }]
          : Array.from({ length: 100 }, (_, i) => ({
              ...hnSignal, id: `first-${i}`, title: `First page ${i}`, status,
              draftMd: "", excerpt: "", why: "",
            })),
        nextPageToken: pageToken ? "" : "page-two",
        newCount: 0n,
      };
    });
    renderGtm(<SignalsView />, { "GtmService.ListSignals": list }, { path: "/gtm/signals" });
    fireEvent.change(await screen.findByLabelText("Status"), { target: { value: status } });
    await screen.findByText("First page 99");
    fireEvent.click(screen.getByText("Next page").closest("button")!);
    expect(await screen.findByText("Beyond the first hundred")).toBeInTheDocument();
    expect(list).toHaveBeenCalledWith(expect.objectContaining({
      statuses: [status], pageToken: "page-two", pageSize: 100,
    }));
    expect(screen.queryByRole("button", { name: "Next page" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Previous page" }));
    await screen.findByText("First page 99");
    fireEvent.click(screen.getByText("Next page").closest("button")!);
    await screen.findByText("Beyond the first hundred");
    fireEvent.change(screen.getByLabelText("Source"), { target: { value: GtmSignalSource.HN } });
    await screen.findByText("First page 99");
    expect(list).toHaveBeenLastCalledWith(expect.objectContaining({
      sources: [GtmSignalSource.HN], pageToken: "",
    }));
    expect(screen.queryByRole("button", { name: "Previous page" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByText("Next page").closest("button")!);
    await screen.findByText("Beyond the first hundred");
    fireEvent.change(screen.getByLabelText("Status"), {
      target: { value: status === GtmSignalStatus.NEW ? GtmSignalStatus.REPLIED : GtmSignalStatus.NEW },
    });
    await screen.findByText("First page 99");
    expect(screen.queryByRole("button", { name: "Previous page" })).not.toBeInTheDocument();
  });

  it("lists signals with their score, why and draft; HN drafts are talking points", async () => {
    renderGtm(<SignalsView />, reads(), { path: "/gtm/signals" });
    expect(
      await screen.findByText("Coffee for a remote team?"),
    ).toBeInTheDocument();
    expect(
      screen.getByText("Asks for a per-person subscription."),
    ).toBeInTheDocument();
    expect(screen.getByLabelText("Score 86")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: TALKING_POINTS_LABEL }));
    expect(screen.getByTestId("gtm-signal-draft")).toHaveTextContent(
      "- Ship to each person",
    );
    expect(
      screen.getByRole("button", { name: /^Draft reply/ }),
    ).toBeInTheDocument();
    const open = screen.getAllByRole("link", { name: "Open thread" })[0];
    expect(open).toHaveAttribute("href", hnSignal.url);
    expect(open).toHaveAttribute("rel", "noopener noreferrer");
  });

  it("renders a third party's markup as text", async () => {
    const { container } = renderGtm(<SignalsView />, reads(), {
      path: "/gtm/signals",
    });
    expect(
      await screen.findByText("<script>alert(1)</script>"),
    ).toBeInTheDocument();
    expect(container.querySelector("script")).toBeNull();
  });

  it("mark replied needs the https URL of the reply", async () => {
    const update = vi.fn((req: unknown) => ({
      signal: { ...hnSignal, ...(req as object) },
    }));
    renderGtm(<SignalsView />, reads(update), { path: "/gtm/signals" });
    await screen.findByText("Coffee for a remote team?");
    const row = screen.getAllByTestId("gtm-signal")[0];
    fireEvent.click(within(row).getByRole("button", { name: "Mark replied" }));
    const dialog = await screen.findByRole("dialog");
    const submit = within(dialog).getByRole("button", { name: "Mark replied" });
    expect(submit).toBeDisabled();
    fireEvent.change(within(dialog).getByLabelText("URL of your reply"), {
      target: { value: "http://example.com/r" },
    });
    expect(submit).toBeDisabled();
    fireEvent.change(within(dialog).getByLabelText("URL of your reply"), {
      target: { value: "https://news.ycombinator.com/item?id=2" },
    });
    fireEvent.click(submit);
    await waitFor(() => expect(update).toHaveBeenCalled());
    expect(update).toHaveBeenCalledWith(
      expect.objectContaining({
        orgId: TEST_ORG,
        id: "sig-hn",
        expectedRevision: 2,
        status: GtmSignalStatus.REPLIED,
        repliedUrl: "https://news.ycombinator.com/item?id=2",
      }),
    );
  });

  it("dismiss sends DISMISSED with the reason", async () => {
    const update = vi.fn((req: unknown) => ({
      signal: { ...hnSignal, ...(req as object) },
    }));
    renderGtm(<SignalsView />, reads(update), { path: "/gtm/signals" });
    await screen.findByText("Coffee for a remote team?");
    fireEvent.click(
      within(screen.getAllByTestId("gtm-signal")[0]).getByRole("button", {
        name: "Dismiss",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText("Reason (optional)"), {
      target: { value: "Not our market" },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Dismiss" }));
    await waitFor(() => expect(update).toHaveBeenCalled());
    expect(update).toHaveBeenCalledWith(
      expect.objectContaining({
        id: "sig-hn",
        status: GtmSignalStatus.DISMISSED,
        dismissReason: "Not our market",
      }),
    );
  });

  it("explains how signals come in when there are none", async () => {
    renderGtm(
      <SignalsView />,
      { "GtmService.ListSignals": { response: { signals: [] } } },
      { path: "/gtm/signals" },
    );
    const empty = await screen.findByTestId("gtm-signals-empty");
    expect(
      within(empty).getByText(/Enable the Signal watch workflow/),
    ).toBeInTheDocument();
    expect(
      within(empty).getByRole("button", { name: "Set up a monitor" }),
    ).toBeInTheDocument();
  });
});

describe("monitors", () => {
  const paused = create(GtmSignalMonitorSchema, {
    id: "mon-1",
    name: "Remote teams",
    queries: {
      hn: create(GtmSignalQueryListSchema, { queries: ["remote team coffee"] }),
    },
    minScore: 0.6,
    status: GtmSignalMonitorStatus.PAUSED,
    createdByKind: GtmActorKind.AGENT,
    revision: 4,
  });

  it("turns a monitor on through UpsertSignalMonitor, on the revision read", async () => {
    const upsert = vi.fn(() => ({
      monitor: { ...paused, status: GtmSignalMonitorStatus.ACTIVE },
    }));
    renderGtm(
      <SignalsView initialTab="monitors" />,
      {
        "GtmService.ListSignalMonitors": { response: { monitors: [paused] } },
        "GtmService.UpsertSignalMonitor": upsert,
      },
      { path: "/gtm/signals" },
    );
    expect(await screen.findByText("remote team coffee")).toBeInTheDocument();
    expect(screen.getByText("Drafted by agent")).toBeInTheDocument();
    fireEvent.click(
      screen.getByRole("button", { name: "Turn on Remote teams" }),
    );
    await waitFor(() => expect(upsert).toHaveBeenCalled());
    expect(upsert).toHaveBeenCalledWith(
      expect.objectContaining({
        orgId: TEST_ORG,
        id: "mon-1",
        expectedRevision: 4,
        status: GtmSignalMonitorStatus.ACTIVE,
        name: "Remote teams",
        queries: {
          hn: expect.objectContaining({ queries: ["remote team coffee"] }),
        },
      }),
    );
  });
});

describe("the overview", () => {
  it("counts the signals to review and links to them", async () => {
    const listSignals = vi.fn(() => ({ signals: [], newCount: 3n }));
    renderGtm(
      <OverviewView />,
      {
        "GtmService.ListStrategies": { response: { strategies: [] } },
        "GtmService.ListCampaigns": { response: { campaigns: [] } },
        "GtmService.ListItems": { response: { items: [] } },
        "GtmService.ListChannels": { response: { channels: [] } },
        "GtmService.ListSignals": listSignals,
      },
      { path: "/gtm" },
    );
    const line = await screen.findByTestId("gtm-overview-signals");
    expect(line).toHaveTextContent("Signals to review · 3");
    expect(line).toHaveAttribute("href", "/gtm/signals");
    expect(listSignals).toHaveBeenCalledWith(
      expect.objectContaining({
        orgId: TEST_ORG,
        statuses: [GtmSignalStatus.NEW],
        pageSize: 1,
      }),
    );
  });
});
