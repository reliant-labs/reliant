// Copyright (c) 2025 Reliant Labs

/**
 * ToastManager over the real Sonner adapter: toasts that share an id replace
 * each other in place, whatever their kind, so a caller that names one id per
 * cause (an automation funding warning per org and model) shows one toast per
 * cause, not one per call.
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { Toaster, toast as sonnerToast } from "sonner";
import { afterEach, describe, expect, it, vi } from "vitest";

const statusLinks = vi.hoisted(() => ({ current: null as { pageUrl: string; summaryUrl: string } | null }));
vi.mock("@/services/controlPlane/systemStatus", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/systemStatus")>()),
  systemStatusLinks: () => statusLinks.current,
}));

import { isOutageShaped, toast } from "../toast-manager";

afterEach(() => {
  act(() => sonnerToast.dismiss());
  cleanup();
  statusLinks.current = null;
});

describe("ToastManager ids", () => {
  it("warnings with the same id replace each other; another id is another toast", async () => {
    render(<Toaster />);

    act(() => {
      toast.warning("first warning", { id: "funding:acme:opus" });
      toast.warning("second warning", { id: "funding:acme:opus" });
    });
    await waitFor(() => expect(screen.getByText("second warning")).toBeTruthy());
    expect(screen.queryByText("first warning")).toBeNull();

    act(() => toast.warning("another cause", { id: "funding:acme:sonnet" }));
    await waitFor(() => expect(screen.getByText("another cause")).toBeTruthy());
    expect(screen.getByText("second warning")).toBeTruthy();
  });

  it("an error with the id of a warning replaces it", async () => {
    render(<Toaster />);

    act(() => toast.warning("about to fail", { id: "same-cause" }));
    await waitFor(() => expect(screen.getByText("about to fail")).toBeTruthy());
    await act(async () => {
      await toast.error(new Error("it failed"), { id: "same-cause" });
    });
    await waitFor(() => expect(screen.queryByText("about to fail")).toBeNull());
  });
});

describe("ToastManager errors that say to try again later", () => {
  const LINKS = { pageUrl: "https://status.reliantlabs.io/", summaryUrl: "https://admin.reliantapi.com/status/v1/summary.json" };

  it("knows an outage-shaped error from a request that was wrong", () => {
    expect(isOutageShaped(new ConnectError("down", Code.Unavailable))).toBe(true);
    expect(isOutageShaped(new TypeError("Failed to fetch"))).toBe(true);
    expect(isOutageShaped(new ConnectError("no", Code.PermissionDenied))).toBe(false);
    expect(isOutageShaped(new Error("Name is required"))).toBe(false);
    expect(isOutageShaped("unavailable")).toBe(false);
  });

  it("offers the status page on an outage-shaped error, where there is one", async () => {
    statusLinks.current = LINKS;
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    render(<Toaster />);
    await act(async () => {
      await toast.error(new ConnectError("upstream connect error", Code.Unavailable));
    });
    fireEvent.click(await screen.findByRole("button", { name: "System status" }));
    expect(open).toHaveBeenCalledWith(LINKS.pageUrl, "_blank", "noopener,noreferrer");
    open.mockRestore();
  });

  it("keeps Copy for any other error, and for every error without a status page", async () => {
    statusLinks.current = LINKS;
    render(<Toaster />);
    await act(async () => {
      await toast.error(new Error("Name is required"), { id: "a" });
    });
    expect(await screen.findByRole("button", { name: "Copy" })).toBeTruthy();
    act(() => sonnerToast.dismiss());

    statusLinks.current = null;
    await act(async () => {
      await toast.error(new ConnectError("down", Code.Unavailable), { id: "b" });
    });
    expect(await screen.findByRole("button", { name: "Copy" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "System status" })).toBeNull();
  });
});
