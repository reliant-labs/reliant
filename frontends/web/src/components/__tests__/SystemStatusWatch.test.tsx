// Copyright (c) 2026 Reliant Labs

/**
 * The notice while the managed service is degraded or down: named components
 * with an icon and a word each, a link to the status page, dismissible per
 * state, gone by itself on recovery, and never for "unknown".
 *
 * Toast buttons are clicked with fireEvent, not userEvent: sonner's pointerdown
 * handler calls setPointerCapture, which jsdom does not implement.
 */

import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { toast as sonnerToast } from "sonner";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Toaster } from "@/lib/toast";
import type { StatusSummary } from "@/lib/systemStatus";
import { setRuntimeConfig } from "@/test/runtimeConfig";

import { SystemStatusWatch } from "../SystemStatusWatch";

const LINKS = { pageUrl: "https://status.example.test/", summaryUrl: "https://cp.example.test/status/v1/summary.json" };

let clock = 1_000_000;
let current: StatusSummary | null = null;
const fetchSummary = vi.fn(async (_url: string) => current);

function summary(status: StatusSummary["status"], components: [string, string, StatusSummary["status"]][]): StatusSummary {
  return { status, components: components.map(([id, name, s]) => ({ id, name, status: s })), postedIncidents: [] };
}

const DEGRADED = summary("degraded", [["api", "API", "operational"], ["llm-gateway", "LLM gateway", "degraded"]]);
const OUTAGE = summary("outage", [["api", "API", "degraded"], ["llm-gateway", "LLM gateway", "outage"]]);
const OPERATIONAL = summary("operational", [["api", "API", "operational"], ["llm-gateway", "LLM gateway", "operational"]]);
const UNKNOWN = summary("unknown", [["api", "API", "unknown"], ["llm-gateway", "LLM gateway", "unknown"]]);

function mount(links: typeof LINKS | null = LINKS) {
  return render(
    <>
      <Toaster />
      <SystemStatusWatch links={links} fetchSummary={fetchSummary} />
    </>,
  );
}

/** The next read: past the focus gap, then a focus. */
async function poll() {
  const before = fetchSummary.mock.calls.length;
  clock += 5 * 60_000;
  act(() => void window.dispatchEvent(new Event("focus")));
  await waitFor(() => expect(fetchSummary.mock.calls.length).toBe(before + 1));
}

beforeEach(() => {
  clock = 1_000_000;
  current = null;
  fetchSummary.mockClear();
  localStorage.clear();
  vi.spyOn(Date, "now").mockImplementation(() => clock);
});

afterEach(() => {
  act(() => void sonnerToast.dismiss());
  cleanup();
  vi.restoreAllMocks();
});

describe("SystemStatusWatch", () => {
  it("names each affected component with an icon and a word, and links the status page", async () => {
    current = OUTAGE;
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    mount();

    expect(await screen.findByText("Service outage")).toBeTruthy();
    expect(screen.getByTestId("system-status-component-llm-gateway").textContent).toBe("LLM gateway: Outage");
    expect(screen.getByTestId("system-status-component-api").textContent).toBe("API: Degraded");
    expect(screen.getByTestId("system-status-component-llm-gateway").querySelector("svg")).toBeTruthy();
    expect(fetchSummary).toHaveBeenCalledWith(LINKS.summaryUrl);

    fireEvent.click(screen.getByRole("button", { name: "System status" }));
    expect(open).toHaveBeenCalledWith(LINKS.pageUrl, "_blank", "noopener,noreferrer");
    // Opening the page is not dismissing the notice.
    expect(screen.getByText("Service outage")).toBeTruthy();
  });

  it("says degraded, and only names the components that are not operational", async () => {
    current = DEGRADED;
    mount();
    expect(await screen.findByText("Service degraded")).toBeTruthy();
    expect(screen.getByTestId("system-status-component-llm-gateway").textContent).toBe("LLM gateway: Degraded");
    expect(screen.queryByTestId("system-status-component-api")).toBeNull();
  });

  it("shows nothing while operational or unknown", async () => {
    current = UNKNOWN;
    mount();
    await waitFor(() => expect(fetchSummary).toHaveBeenCalledTimes(1));
    current = OPERATIONAL;
    await poll();
    expect(screen.queryByTestId("system-status-notice")).toBeNull();
  });

  it("goes away by itself when the service recovers, without remembering a dismissal", async () => {
    current = DEGRADED;
    mount();
    expect(await screen.findByText("Service degraded")).toBeTruthy();
    current = OPERATIONAL;
    await poll();
    await waitFor(() => expect(screen.queryByText("Service degraded")).toBeNull());
    current = DEGRADED;
    await poll();
    expect(await screen.findByText("Service degraded")).toBeTruthy();
  });

  it("stays dismissed for the same state, across a reload, and comes back when the state changes", async () => {
    current = DEGRADED;
    const view = mount();
    expect(await screen.findByText("Service degraded")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: /close/i }));
    await waitFor(() => expect(screen.queryByText("Service degraded")).toBeNull());

    await poll();
    expect(screen.queryByText("Service degraded")).toBeNull();

    // A reload: the same state stays dismissed.
    view.unmount();
    mount();
    await waitFor(() => expect(fetchSummary).toHaveBeenCalled());
    expect(screen.queryByText("Service degraded")).toBeNull();

    current = OUTAGE;
    await poll();
    expect(await screen.findByText("Service outage")).toBeTruthy();
  });

  it.each([DEGRADED, OUTAGE])("notifies again after a dismissed state recovers, even across reloads (%s)", async (state) => {
    current = state;
    const view = mount();
    expect(await screen.findByTestId("system-status-notice")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: /close/i }));
    await waitFor(() => expect(screen.queryByTestId("system-status-notice")).toBeNull());

    current = OPERATIONAL;
    await poll();
    view.unmount();
    current = state;
    mount();
    expect(await screen.findByTestId("system-status-notice")).toBeTruthy();
  });

  it("does not forget a dismissal when the status is unknown or unreadable", async () => {
    current = OUTAGE;
    mount();
    expect(await screen.findByText("Service outage")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: /close/i }));
    await waitFor(() => expect(screen.queryByText("Service outage")).toBeNull());

    for (const unavailable of [UNKNOWN, null]) {
      current = unavailable;
      await poll();
      current = OUTAGE;
      await poll();
      expect(screen.queryByText("Service outage")).toBeNull();
    }
  });

  it("keeps the last notice when a read fails", async () => {
    current = DEGRADED;
    mount();
    expect(await screen.findByText("Service degraded")).toBeTruthy();
    fetchSummary.mockRejectedValueOnce(new TypeError("Failed to fetch"));
    await poll();
    expect(screen.getByText("Service degraded")).toBeTruthy();
  });

  it("reads nothing where there is no status page", async () => {
    current = OUTAGE;
    mount(null);
    await act(async () => {});
    expect(fetchSummary).not.toHaveBeenCalled();
  });

  it("reads nothing in fixture mode, whose page reaches no backend", async () => {
    setRuntimeConfig({ FIXTURES_SCENARIO: "shop" });
    current = OUTAGE;
    mount();
    await act(async () => {});
    expect(fetchSummary).not.toHaveBeenCalled();
  });
});
